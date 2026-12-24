package hub

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/axpace/axpace/internal/config"
	"github.com/axpace/axpace/internal/executor"
)

func (h *Hub) adminCrudRoutes() {
	m := h.mux
	m.HandleFunc("POST /axpace/api/spaces", h.handleCreateSpace)
	m.HandleFunc("PATCH /axpace/api/spaces/{name}", h.handleUpdateSpace)
	m.HandleFunc("DELETE /axpace/api/spaces/{name}", h.handleDeleteSpace)
	m.HandleFunc("PUT /axpace/api/spaces/{name}/publish", h.handlePublishSpace)
	m.HandleFunc("DELETE /axpace/api/spaces/{name}/publish", h.handleUnpublishSpace)
}

func (h *Hub) loadAndMutateConfig(fn func(cfg *config.Config) error) error {
	if h.opts.Reload == nil || h.opts.SaveConfig == nil {
		return errors.New("이 허브는 설정 변경 API를 지원하지 않습니다")
	}
	h.cfgMu.Lock()
	defer h.cfgMu.Unlock()

	cfg, err := h.opts.Reload()
	if err != nil {
		return err
	}
	if err := fn(cfg); err != nil {
		return err
	}
	if err := h.opts.SaveConfig(cfg); err != nil {
		return err
	}
	h.SetCustomRunners(cfg.CustomRunners)
	ch := h.SetSpaces(cfg.Spaces)
	if len(ch.Failed) > 0 {
		for k, v := range ch.Failed {
			return fmt.Errorf("스페이스 %s 적용 실패: %s", k, v)
		}
	}
	h.SetDirectory(cfg.Directory)
	h.SetLedger(cfg.Ledger)
	return nil
}

type createSpaceRequest struct {
	Name        string   `json:"name"`
	Runner      string   `json:"runner"`
	Description string   `json:"description,omitempty"`
	Cwd         string   `json:"cwd,omitempty"`
	Model       string   `json:"model,omitempty"`
	Bin         string   `json:"bin,omitempty"`
	Args        []string `json:"args,omitempty"`
	URL         string   `json:"url,omitempty"`
}

func (h *Hub) handleCreateSpace(w http.ResponseWriter, r *http.Request) {
	var req createSpaceRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	req.Runner = strings.TrimSpace(req.Runner)
	if req.Runner == "" {
		req.Runner = config.RunnerClaude
	}
	if err := config.ValidateName(req.Name); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}

	var statusErr int = http.StatusBadRequest
	err := h.loadAndMutateConfig(func(cfg *config.Config) error {
		if err := cfg.ValidateRunner(req.Runner); err != nil {
			return err
		}
		if cfg.Find(req.Name) != nil {
			statusErr = http.StatusConflict
			return fmt.Errorf("이미 있는 스페이스입니다: %s", req.Name)
		}
		sc := config.Space{
			Name:        req.Name,
			Runner:      req.Runner,
			Description: strings.TrimSpace(req.Description),
			Cwd:         strings.TrimSpace(req.Cwd),
			Model:       strings.TrimSpace(req.Model),
			Bin:         strings.TrimSpace(req.Bin),
			Args:        req.Args,
			URL:         strings.TrimSpace(req.URL),
		}
		if err := normalizeSpaceFields(&sc); err != nil {
			return err
		}
		cfg.Spaces = append(cfg.Spaces, sc)
		return nil
	})
	if err != nil {
		writeErr(w, statusErr, err)
		return
	}
	s, ok := h.space(req.Name)
	if !ok {
		writeErr(w, http.StatusInternalServerError, errors.New("스페이스 생성 후 조회에 실패했습니다"))
		return
	}
	writeJSON(w, http.StatusCreated, h.spaceInfo(req.Name, s))
}

type updateSpaceRequest struct {
	Description *string   `json:"description"`
	Cwd         *string   `json:"cwd"`
	Model       *string   `json:"model"`
	Bin         *string   `json:"bin"`
	Args        *[]string `json:"args"`
	URL         *string   `json:"url"`
}

func (h *Hub) handleUpdateSpace(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	var req updateSpaceRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	statusErr := http.StatusBadRequest
	err := h.loadAndMutateConfig(func(cfg *config.Config) error {
		sp := cfg.Find(name)
		if sp == nil {
			statusErr = http.StatusNotFound
			return fmt.Errorf("없는 스페이스입니다: %s", name)
		}
		if req.Description != nil {
			sp.Description = strings.TrimSpace(*req.Description)
		}
		if req.Cwd != nil {
			sp.Cwd = strings.TrimSpace(*req.Cwd)
		}
		if req.Model != nil {
			sp.Model = strings.TrimSpace(*req.Model)
		}
		if req.Bin != nil {
			sp.Bin = strings.TrimSpace(*req.Bin)
		}
		if req.Args != nil {
			sp.Args = append([]string(nil), (*req.Args)...)
		}
		if req.URL != nil {
			sp.URL = strings.TrimSpace(*req.URL)
		}
		return normalizeSpaceFields(sp)
	})
	if err != nil {
		writeErr(w, statusErr, err)
		return
	}
	s, ok := h.space(name)
	if !ok {
		writeErr(w, http.StatusNotFound, fmt.Errorf("없는 스페이스입니다: %s", name))
		return
	}
	writeJSON(w, http.StatusOK, h.spaceInfo(name, s))
}

func (h *Hub) handleDeleteSpace(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	statusErr := http.StatusBadRequest
	err := h.loadAndMutateConfig(func(cfg *config.Config) error {
		if !cfg.Remove(name) {
			statusErr = http.StatusNotFound
			return fmt.Errorf("없는 스페이스입니다: %s", name)
		}
		return nil
	})
	if err != nil {
		writeErr(w, statusErr, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"removed": name})
}

type publishSpaceRequest struct {
	Skill     string            `json:"skill,omitempty"`
	Tags      []string          `json:"tags,omitempty"`
	Output    []string          `json:"output,omitempty"`
	Input     []string          `json:"input,omitempty"`
	Examples  []string          `json:"examples,omitempty"`
	Approval  config.Approval   `json:"approval"`
	Price     *int              `json:"price,omitempty"`
	Isolation *config.Isolation `json:"isolation,omitempty"`
}

func (h *Hub) handlePublishSpace(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	var req publishSpaceRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	pub := config.Publish{
		Skill:     req.Skill,
		Tags:      req.Tags,
		Output:    req.Output,
		Input:     req.Input,
		Examples:  req.Examples,
		Approval:  req.Approval,
		Isolation: req.Isolation,
	}
	if req.Price != nil {
		pub.Price = *req.Price
	}
	if pub.Approval.Default == "" {
		pub.Approval.Default = config.ApproveManual
	}
	if err := validatePublish(&pub); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}

	statusErr := http.StatusBadRequest
	err := h.loadAndMutateConfig(func(cfg *config.Config) error {
		sp := cfg.Find(name)
		if sp == nil {
			statusErr = http.StatusNotFound
			return fmt.Errorf("없는 스페이스입니다: %s", name)
		}
		if cfg.IsCLIRunner(sp.Runner) {
			drv, derr := executor.ResolveDriver(sp.Runner, cfg.CustomRunners)
			if derr != nil {
				return derr
			}
			if !drv.Info().Caps.HasNativeRestrict && pub.Isolation.EffectiveMode() == config.IsolationProcess {
				return fmt.Errorf("러너 %s는 자체 제한 모드가 없으므로 외부 공개 시 sandbox 또는 container 격리 모드를 지정해야 합니다", sp.Runner)
			}
		}
		cp := pub
		if req.Price == nil {
			if sp.Publish != nil {
				cp.Price = sp.Publish.Price
			} else if strings.TrimSpace(cfg.Ledger.URL) != "" || h.ledgerURL() != "" {
				cp.Price = config.DefaultPublishPrice
			}
		}
		if cp.Isolation != nil {
			cp.Isolation = cp.Isolation.Clone()
		}
		sp.Publish = &cp
		return nil
	})
	if err != nil {
		writeErr(w, statusErr, err)
		return
	}
	s, ok := h.space(name)
	if !ok {
		writeErr(w, http.StatusNotFound, fmt.Errorf("없는 스페이스입니다: %s", name))
		return
	}
	writeJSON(w, http.StatusOK, h.spaceInfo(name, s))
}

func (h *Hub) handleUnpublishSpace(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	statusErr := http.StatusBadRequest
	err := h.loadAndMutateConfig(func(cfg *config.Config) error {
		sp := cfg.Find(name)
		if sp == nil {
			statusErr = http.StatusNotFound
			return fmt.Errorf("없는 스페이스입니다: %s", name)
		}
		sp.Publish = nil
		return nil
	})
	if err != nil {
		writeErr(w, statusErr, err)
		return
	}
	s, ok := h.space(name)
	if !ok {
		writeErr(w, http.StatusNotFound, fmt.Errorf("없는 스페이스입니다: %s", name))
		return
	}
	writeJSON(w, http.StatusOK, h.spaceInfo(name, s))
}

func normalizeSpaceFields(sc *config.Space) error {
	if sc.Runner == config.RunnerExec && strings.TrimSpace(sc.Bin) == "" {
		return errors.New("exec 러너는 실행 파일 경로(bin)가 필요합니다")
	}
	switch sc.Runner {
	case config.RunnerRemoteA2A:
		sc.URL = strings.TrimRight(strings.TrimSpace(sc.URL), "/")
		u, err := url.Parse(sc.URL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return fmt.Errorf("remote-a2a 러너에는 올바른 http(s) url이 필요합니다: %q", sc.URL)
		}
		sc.Cwd = ""
	case config.RunnerEcho:
		sc.Cwd = ""
	case config.RunnerRemoteBridge, config.RunnerHuman:
		if sc.Cwd != "" {
			abs, err := filepath.Abs(sc.Cwd)
			if err != nil {
				return err
			}
			fi, err := os.Stat(abs)
			if err != nil || !fi.IsDir() {
				return fmt.Errorf("스페이스 폴더가 없습니다: %s", abs)
			}
			sc.Cwd = abs
		}
	default:
		if sc.Cwd == "" {
			sc.Cwd = "."
		}
		abs, err := filepath.Abs(sc.Cwd)
		if err != nil {
			return err
		}
		fi, err := os.Stat(abs)
		if err != nil || !fi.IsDir() {
			return fmt.Errorf("스페이스 폴더가 없습니다: %s", abs)
		}
		sc.Cwd = abs
	}
	return nil
}
