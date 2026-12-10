package hub

import (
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
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, InternalBase+path, nil)
	if err != nil {
		return err
	}
	resp, err := SocketHTTPClient(socket).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode == http.StatusNotFound {
		return ErrNotFound
	}
	if resp.StatusCode != http.StatusOK {
		var e struct{ Error string }
		if json.Unmarshal(body, &e) == nil && e.Error != "" {
			return errors.New(e.Error)
		}
		return fmt.Errorf("허브 응답 %s", resp.Status)
	}
	return json.Unmarshal(body, out)
}
