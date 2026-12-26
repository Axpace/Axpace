package platform

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"github.com/axpace/axpace/internal/config"
	"github.com/axpace/axpace/internal/hub"
	"github.com/axpace/axpace/internal/identity"
	"github.com/axpace/axpace/internal/relay"
	"github.com/axpace/axpace/internal/store"
)

// DemoHubID returns the hub ID of the embedded official demo hub, if started.
func (s *Server) DemoHubID() string {
	s.demoMu.Lock()
	defer s.demoMu.Unlock()
	return s.demoHubID
}

// StartDemoHub starts an embedded official hub publishing two isolated echo Spaces
// (sandbox-echo at 0 cr and escrow-demo at 10 cr) connected over the platform relay
// and registered in the central directory. It is safe to call more than once.
func (s *Server) StartDemoHub(ctx context.Context) error {
	s.demoMu.Lock()
	defer s.demoMu.Unlock()
	if s.demoHub != nil {
		return nil
	}

	demoDir := filepath.Join(s.cfg.DataDir, "demo-hub")
	if err := os.MkdirAll(demoDir, 0o700); err != nil {
		return err
	}

	keyPath := filepath.Join(demoDir, config.KeyFile)
	priv, err := identity.LoadKey(keyPath)
	if errors.Is(err, os.ErrNotExist) {
		priv, err = identity.GenerateKey(keyPath)
	}
	if err != nil {
		return err
	}

	demoDB, err := store.Open(filepath.Join(demoDir, config.DBFile))
	if err != nil {
		return err
	}

	hubID := identity.HubIDOf(priv)
	pubURL := relay.HubURL(s.cfg.URL, hubID)
	demoSpaces := []config.Space{
		{
			Name:        "sandbox-echo",
			Runner:      config.RunnerEcho,
			Description: "Official Axpace live demo Space (free, 0 cr). Echoes messages, returns a sample PNG on '/image <name>', or tests multi-turn input on '/ask <question>'.",
			Publish: &config.Publish{
				Skill:    "Interactive A2A Echo & Artifact Sandbox",
				Tags:     []string{"official", "demo", "free", "echo", "a2a", "sandbox"},
				Examples: []string{"Hello Axpace!", "/image axpace", "/ask What should we build next?"},
				Input:    []string{"text/plain"},
				Output:   []string{"text/plain", "image/png"},
				Price:    0,
				Approval: config.Approval{
					Default: config.ApproveAuto,
					Limits: config.Limits{
						PerPeerPerDay: 60,
						Concurrent:    4,
						MaxInputMB:    1,
					},
				},
			},
		},
		{
			Name:        "escrow-demo",
			Runner:      config.RunnerEcho,
			Description: "Official Axpace escrow credit demo Space (10 cr). Try end-to-end A2A credit escrow holds, Ed25519 dual-signed receipts, and free-credit settlement.",
			Publish: &config.Publish{
				Skill:    "Escrow Credit Settlement Demo (10 cr)",
				Tags:     []string{"official", "demo", "escrow", "credits", "a2a"},
				Examples: []string{"Run a 10 cr escrow settlement test", "/image receipt", "/ask Confirm task parameters"},
				Input:    []string{"text/plain"},
				Output:   []string{"text/plain", "image/png"},
				Price:    config.DefaultPublishPrice,
				Approval: config.Approval{
					Default: config.ApproveAuto,
					Limits: config.Limits{
						PerPeerPerDay: 30,
						Concurrent:    4,
						MaxInputMB:    1,
					},
				},
			},
		},
	}

	dh, err := hub.New(hub.Options{
		Socket:         filepath.Join(demoDir, "axpace.sock"),
		HubID:          hubID,
		Key:            priv,
		Spaces:         demoSpaces,
		DB:             demoDB,
		Public:         config.Public{URL: pubURL, Name: "axpace-official"},
		Directory:      config.Directory{URL: s.cfg.URL},
		Ledger:         config.Ledger{URL: s.cfg.URL},
		HTTPClient:     s.HTTPClient,
		RefreshEvery:   -1,
		AllowLocalPush: s.cfg.AllowHTTP,
		Now:            s.Now,
		Logger:         s.Log.With("subsystem", "demo-hub"),
	})
	if err != nil {
		_ = demoDB.Close()
		return err
	}

	s.demoHub = dh
	s.demoHubID = hubID
	s.demoDB = demoDB

	runCtx, runCancel := context.WithCancel(s.ctx)
	stopAfter := context.AfterFunc(ctx, runCancel)

	s.trackWg.Add(2)
	go func() {
		defer s.trackWg.Done()
		dh.Background(runCtx)
	}()
	go func() {
		defer func() {
			stopAfter()
			runCancel()
			s.trackWg.Done()
		}()
		rc := &relay.Client{
			RelayURL:   s.cfg.URL,
			Key:        priv,
			Handler:    dh.PublicHandler(),
			HTTPClient: s.HTTPClient,
			Now:        s.Now,
			Log:        s.Log.With("subsystem", "demo-relay"),
			OnStatus:   dh.SetRelayStatus,
		}
		if err := rc.Run(runCtx); err != nil && !errors.Is(err, context.Canceled) {
			s.Log.Warn("official demo hub relay stopped", "err", err)
		}
	}()

	s.Log.Info("official demo hub started",
		"hubId", hubID,
		"publicUrl", pubURL,
		"spaces", []string{"sandbox-echo", "escrow-demo"},
	)
	return nil
}
