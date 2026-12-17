package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// CustomRunner defines a declarative CLI agent runner stored in <home>/runners/<name>.yaml.
type CustomRunner struct {
	Name              string            `yaml:"name"`
	Description       string            `yaml:"description,omitempty"`
	Bin               string            `yaml:"bin"`
	Args              []string          `yaml:"args,omitempty"`
	ResumeArgs        []string          `yaml:"resumeArgs,omitempty"`
	ModelFlag         string            `yaml:"modelFlag,omitempty"`
	PromptVia         string            `yaml:"promptVia,omitempty"`         // "stdin" (default) or "arg"
	OutputFormat      string            `yaml:"outputFormat,omitempty"`      // "text" (default), "json", "jsonl"
	ResultField       string            `yaml:"resultField,omitempty"`       // optional dot-path in JSON/JSONL
	SessionField      string            `yaml:"sessionField,omitempty"`      // optional dot-path in JSON/JSONL
	Env               map[string]string `yaml:"env,omitempty"`               // owner-only extra env vars
	HasNativeRestrict bool              `yaml:"hasNativeRestrict,omitempty"` // default false
}

// ValidateCustomRunner checks a declarative custom runner definition.
func ValidateCustomRunner(r CustomRunner) error {
	if err := ValidateName(r.Name); err != nil {
		return fmt.Errorf("커스텀 러너 %w", err)
	}
	for _, builtin := range SupportedRunners {
		if r.Name == builtin {
			return fmt.Errorf("커스텀 러너 이름 %q는 기본 러너와 겹칠 수 없습니다", r.Name)
		}
	}
	if strings.TrimSpace(r.Bin) == "" {
		return fmt.Errorf("커스텀 러너 %q에는 bin(실행 파일)이 필요합니다", r.Name)
	}
	switch r.PromptVia {
	case "", "stdin", "arg":
	default:
		return fmt.Errorf("커스텀 러너 %q의 promptVia(%q)는 stdin 또는 arg여야 합니다", r.Name, r.PromptVia)
	}
	switch r.OutputFormat {
	case "", "text", "json", "jsonl":
	default:
		return fmt.Errorf("커스텀 러너 %q의 outputFormat(%q)은 text, json, jsonl 중 하나여야 합니다", r.Name, r.OutputFormat)
	}
	for k := range r.Env {
		if !envNameRe.MatchString(k) {
			return fmt.Errorf("커스텀 러너 %q의 환경 변수 이름 %q가 올바르지 않습니다", r.Name, k)
		}
		if strings.HasPrefix(k, "AXPACE_") {
			return fmt.Errorf("커스텀 러너 %q에 Axpace 내부 환경 변수 %q를 지정할 수 없습니다", r.Name, k)
		}
	}
	return nil
}

// LoadCustomRunners reads all custom runner YAML files from <home>/runners/*.{yaml,yml}.
func LoadCustomRunners(home string) (map[string]CustomRunner, error) {
	out := map[string]CustomRunner{}
	dir := filepath.Join(home, RunnersDir)
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return out, nil
	}
	if err != nil {
		return nil, fmt.Errorf("커스텀 러너 디렉터리 읽기 실패: %w", err)
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	for _, ent := range entries {
		if ent.IsDir() {
			continue
		}
		name := ent.Name()
		ext := strings.ToLower(filepath.Ext(name))
		if ext != ".yaml" && ext != ".yml" {
			continue
		}
		path := filepath.Join(dir, name)
		b, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("커스텀 러너 파일 %s 읽기 실패: %w", name, err)
		}
		var r CustomRunner
		if err := yaml.Unmarshal(b, &r); err != nil {
			return nil, fmt.Errorf("커스텀 러너 파일 %s 파싱 실패: %w", name, err)
		}
		if strings.TrimSpace(r.Name) == "" {
			r.Name = strings.TrimSuffix(name, filepath.Ext(name))
		}
		if err := ValidateCustomRunner(r); err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		if _, dup := out[r.Name]; dup {
			return nil, fmt.Errorf("커스텀 러너 %q가 중복 정의되었습니다 (%s)", r.Name, name)
		}
		out[r.Name] = r
	}
	return out, nil
}

// SaveCustomRunner validates and writes a custom runner to <home>/runners/<name>.yaml.
func SaveCustomRunner(home string, r CustomRunner) error {
	if err := ValidateCustomRunner(r); err != nil {
		return err
	}
	dir := filepath.Join(home, RunnersDir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	b, err := yaml.Marshal(&r)
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, r.Name+".yaml"), b, 0o600)
}

// RemoveCustomRunner deletes <home>/runners/<name>.yaml (or .yml) and reports whether it existed.
func RemoveCustomRunner(home, name string) (bool, error) {
	if err := ValidateName(name); err != nil {
		return false, err
	}
	dir := filepath.Join(home, RunnersDir)
	removed := false
	for _, ext := range []string{".yaml", ".yml"} {
		p := filepath.Join(dir, name+ext)
		if err := os.Remove(p); err == nil {
			removed = true
		} else if !errors.Is(err, os.ErrNotExist) {
			return removed, err
		}
	}
	return removed, nil
}
