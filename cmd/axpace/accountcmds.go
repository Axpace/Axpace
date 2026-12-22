package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/axpace/axpace/internal/config"
	"github.com/axpace/axpace/internal/identity"
)

const pairDomain = "axpace/pair/v1\x00"

func newLoginCmd() *cobra.Command {
	var platformURL string
	var noConfigure bool
	cmd := &cobra.Command{
		Use:   "login",
		Short: tr("Link this local hub to your Axpace web account for remote dashboard control and payouts", "로컬 허브를 Axpace 웹 계정에 연결해 원격 대시보드 관리 및 정산 활성화"),
		Long: tr(
			"Links your local hub (hub:<id>) to your Axpace web account via OAuth Device Flow and an Ed25519 challenge signature.\nYour private key (hub.key) never leaves your machine; only the verification result is stored on the server.",
			"OAuth Device Flow와 Ed25519 챌린지 서명으로 내 로컬 허브(hub:<id>)를 Axpace-web 계정에 연결합니다.\n개인키(hub.key)는 로컬에만 머무르며, 서버에는 서명 검증 결과만 저장됩니다.",
		),
		Example: `  axpace login
  axpace login --platform https://api.axpace.app`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			e, err := loadEnv()
			if err != nil {
				return err
			}
			if platformURL == "" {
				platformURL = strings.TrimSpace(os.Getenv("AXPACE_PLATFORM_URL"))
			}
			if platformURL == "" {
				platformURL = strings.TrimSpace(e.cfg.Platform.URL)
			}
			if platformURL == "" {
				platformURL = defaultPlatformURL
			}
			platformURL = strings.TrimRight(platformURL, "/")
			if err := checkPublicURL(platformURL); err != nil {
				return err
			}

			priv, err := identity.LoadKey(filepath.Join(e.home, config.KeyFile))
			if err != nil {
				return err
			}
			hubID := identity.HubIDOf(priv)
			hubName := e.cfg.Public.Name
			if hubName == "" {
				if hn, herr := os.Hostname(); herr == nil {
					hubName = hn
				}
			}

			hc := &http.Client{Timeout: 15 * time.Second}
			startReq, _ := json.Marshal(map[string]string{"hubId": hubID, "hubName": hubName})
			resp, err := hc.Post(platformURL+"/api/device/start", "application/json", bytes.NewReader(startReq))
			if err != nil {
				return fmt.Errorf(tr("failed to connect to platform server (%s): %w", "플랫폼 서버 연결 실패 (%s): %w"), platformURL, err)
			}
			var startOut struct {
				DeviceCode      string `json:"deviceCode"`
				UserCode        string `json:"userCode"`
				Challenge       string `json:"challenge"`
				VerificationURL string `json:"verificationUrl"`
				ExpiresIn       int    `json:"expiresIn"`
				Error           string `json:"error"`
			}
			_ = json.NewDecoder(resp.Body).Decode(&startOut)
			resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				if startOut.Error != "" {
					return errors.New(startOut.Error)
				}
				return fmt.Errorf(tr("failed to start pairing: %s", "페어링 시작 실패: %s"), resp.Status)
			}

			out := cmd.OutOrStdout()
			fmt.Fprintf(out, tr("Hub ID: %s\n", "허브 ID: %s\n"), hubID)
			fmt.Fprintf(out, tr("Open the URL below in your browser, sign in, and approve the code:\n\n  %s\n\n", "브라우저에서 아래 주소를 열고 로그인한 뒤 코드를 승인하세요:\n\n  %s\n\n"), startOut.VerificationURL)
			fmt.Fprintf(out, tr("Verification code: %s  (waiting...)\n", "인증 코드: %s  (대기 중...)\n"), startOut.UserCode)

			pub := priv.Public().(ed25519.PublicKey)
			sig := base64.RawURLEncoding.EncodeToString(ed25519.Sign(priv, []byte(pairDomain+startOut.DeviceCode+":"+startOut.Challenge)))
			pollPayload, _ := json.Marshal(map[string]any{
				"deviceCode": startOut.DeviceCode,
				"jwk":        identity.PublicJWK(pub),
				"signature":  sig,
			})

			deadline := time.Now().Add(time.Duration(max(startOut.ExpiresIn, 600)) * time.Second)
			ticker := time.NewTicker(2 * time.Second)
			defer ticker.Stop()

			for {
				select {
				case <-cmd.Context().Done():
					return cmd.Context().Err()
				case <-ticker.C:
					if time.Now().After(deadline) {
						return errors.New(tr("pairing verification timed out", "페어링 인증 시간이 만료되었습니다"))
					}
					approved, cfgOut, perr := pollDeviceOnce(cmd.Context(), hc, platformURL, pollPayload)
					if perr != nil {
						return perr
					}
					if !approved {
						continue
					}
					if !noConfigure {
						e.cfg.Platform = config.Platform{URL: platformURL}
						if cfgOut.RelayURL != "" {
							e.cfg.Relay = config.Relay{URL: cfgOut.RelayURL, Control: true}
						}
						if cfgOut.DirectoryURL != "" {
							e.cfg.Directory = config.Directory{URL: cfgOut.DirectoryURL}
						}
						if cfgOut.LedgerURL != "" {
							e.cfg.Ledger = config.Ledger{URL: cfgOut.LedgerURL}
						}
						if err := config.Save(e.home, e.cfg); err != nil {
							return err
						}
					}
					fmt.Fprintf(out, tr("\nLinked! Hub %s is now paired with your web account.\n", "\n연결 완료! 허브 %s가 웹 계정에 페어링되었습니다.\n"), hubID)
					if !noConfigure {
						fmt.Fprintln(out, tr("Updated config.yaml with platform, relay (remote control), directory, and ledger URLs.", "config.yaml에 플랫폼·중계(원격 제어)·디렉터리·크레딧 원장 주소를 반영했습니다."))
						if e.hubRunning(cmd.Context()) {
							_ = e.reloadHub(cmd.Context(), io.Discard)
							fmt.Fprintln(out, tr("Run `axpace restart` to activate the relay and remote control tunnels.", "중계 터널과 원격 제어 터널을 활성화하려면 `axpace restart`를 실행하세요."))
						} else {
							fmt.Fprintln(out, tr("Next: run `axpace serve -d` to start the hub and manage it from the web dashboard.", "다음: `axpace serve -d`로 허브를 시작하면 웹 대시보드에서 바로 관리할 수 있습니다."))
						}
					}
					return nil
				}
			}
		},
	}
	cmd.Flags().StringVar(&platformURL, "platform", "", tr("Axpace platform server URL (default https://api.axpace.app)", "Axpace 플랫폼 서버 주소 (기본 https://api.axpace.app)"))
	cmd.Flags().BoolVar(&noConfigure, "no-configure", false, tr("Do not automatically update relay/directory/ledger in config.yaml", "config.yaml의 relay/directory/ledger 설정을 자동으로 바꾸지 않음"))
	return cmd
}

type devicePollConfig struct {
	Status       string `json:"status"`
	HubID        string `json:"hubId"`
	RelayURL     string `json:"relayUrl"`
	DirectoryURL string `json:"directoryUrl"`
	LedgerURL    string `json:"ledgerUrl"`
	Error        string `json:"error"`
}

func pollDeviceOnce(ctx context.Context, hc *http.Client, platformURL string, payload []byte) (bool, devicePollConfig, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, platformURL+"/api/device/poll", bytes.NewReader(payload))
	if err != nil {
		return false, devicePollConfig{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := hc.Do(req)
	if err != nil {
		return false, devicePollConfig{}, nil
	}
	defer resp.Body.Close()
	var out devicePollConfig
	_ = json.NewDecoder(resp.Body).Decode(&out)
	if resp.StatusCode != http.StatusOK {
		if out.Error != "" {
			return false, out, errors.New(out.Error)
		}
		return false, out, fmt.Errorf(tr("pairing check failed: %s", "페어링 확인 실패: %s"), resp.Status)
	}
	return out.Status == "approved", out, nil
}
