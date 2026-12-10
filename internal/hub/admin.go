package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"
)

// ErrNotFound is returned by Admin for a 404 answer.
var ErrNotFound = errors.New("찾을 수 없습니다")

// Admin calls the hub's admin API on the socket and decodes the JSON answer into out.
func Admin(ctx context.Context, socket, path string, out any) error {
	return AdminDo(ctx, socket, http.MethodGet, path, nil, out)
}

// AdminDo calls the admin API with a method and an optional JSON body. Adding a peer fetches
// another hub, so the call may take up to a minute.
func AdminDo(ctx context.Context, socket, method, path string, body, out any) error {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, InternalBase+path, rd)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := SocketHTTPClient(socket).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		var e struct{ Error string }
		if json.Unmarshal(b, &e) == nil && e.Error != "" {
			if resp.StatusCode == http.StatusNotFound {
				return fmt.Errorf("%w: %s", ErrNotFound, e.Error)
			}
			return errors.New(e.Error)
		}
		if resp.StatusCode == http.StatusNotFound {
			return ErrNotFound
		}
		return fmt.Errorf("허브 응답 %s", resp.Status)
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(b, out)
}
