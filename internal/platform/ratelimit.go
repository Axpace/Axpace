package platform

import (
	"errors"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"golang.org/x/time/rate"
)

const (
	maxPlatformLimiters  = 10000
	limiterSweepInterval = time.Minute
)

type ipLimiter struct {
	lim      *rate.Limiter
	lastSeen time.Time
}

func (s *Server) authRPM() int {
	if s.cfg.AuthRatePerMin == 0 {
		return 30
	}
	return s.cfg.AuthRatePerMin
}

func (s *Server) deviceRPM() int {
	if s.cfg.AuthRatePerMin < 0 {
		return -1
	}
	if s.cfg.AuthRatePerMin == 0 {
		return 60
	}
	return max(s.cfg.AuthRatePerMin*2, 30)
}

func (s *Server) orderRPM() int {
	if s.cfg.OrderRatePerMin == 0 {
		return 30
	}
	return s.cfg.OrderRatePerMin
}

func (s *Server) apiRPM() int {
	if s.cfg.APIRatePerMin == 0 {
		return 120
	}
	return s.cfg.APIRatePerMin
}

func (s *Server) withRateLimit(bucket string, rpm int, next http.HandlerFunc) http.HandlerFunc {
	if rpm < 0 {
		return next
	}
	return func(w http.ResponseWriter, r *http.Request) {
		ip := s.clientIP(r)
		now := s.Now()
		key := bucket + ":" + ip

		s.limiterMu.Lock()
		if len(s.limiters) >= maxPlatformLimiters || (len(s.limiters) > 1000 && now.Sub(s.lastLimiterSweep) >= limiterSweepInterval) {
			for k, v := range s.limiters {
				if now.Sub(v.lastSeen) > 10*time.Minute {
					delete(s.limiters, k)
				}
			}
			s.lastLimiterSweep = now
		}
		entry := s.limiters[key]
		if entry == nil {
			if len(s.limiters) >= maxPlatformLimiters {
				s.limiterMu.Unlock()
				if s.mRateLimited != nil {
					s.mRateLimited.With(bucket).Inc()
				}
				w.Header().Set("Retry-After", "60")
				writeErr(w, http.StatusTooManyRequests, errors.New("요청이 너무 많습니다. 잠시 후 다시 시도하세요"))
				return
			}
			burst := max(rpm/4, 1)
			entry = &ipLimiter{lim: rate.NewLimiter(rate.Every(time.Minute/time.Duration(rpm)), burst)}
			s.limiters[key] = entry
		}
		entry.lastSeen = now
		allowed := entry.lim.AllowN(now, 1)
		s.limiterMu.Unlock()

		if !allowed {
			if s.mRateLimited != nil {
				s.mRateLimited.With(bucket).Inc()
			}
			w.Header().Set("Retry-After", "60")
			writeErr(w, http.StatusTooManyRequests, errors.New("요청이 너무 많습니다. 잠시 후 다시 시도하세요"))
			return
		}
		next(w, r)
	}
}

func (s *Server) clientIP(r *http.Request) string {
	remoteHost := r.RemoteAddr
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		remoteHost = host
	}
	remoteAddr, err := netip.ParseAddr(strings.TrimSpace(remoteHost))
	if err != nil {
		return "invalid"
	}
	remoteAddr = remoteAddr.Unmap()
	isTrustedPeer := !isPublicIP(remoteAddr) && !remoteAddr.IsUnspecified()
	if isTrustedPeer && (s.cfg.TrustProxy || s.cfg.ClientIPHeader != "") {
		if hdr := strings.TrimSpace(s.cfg.ClientIPHeader); hdr != "" {
			if addr, ok := parseForwardedIP(r.Header.Get(hdr)); ok {
				return addr.String()
			}
		} else {
			if addr, ok := parseForwardedIP(r.Header.Get("X-Forwarded-For")); ok {
				return addr.String()
			}
			if addr, ok := parseForwardedIP(r.Header.Get("X-Real-IP")); ok {
				return addr.String()
			}
		}
	}
	return remoteAddr.String()
}

func parseForwardedIP(header string) (netip.Addr, bool) {
	if header == "" {
		return netip.Addr{}, false
	}
	parts := strings.Split(header, ",")
	var fallback netip.Addr
	for i := len(parts) - 1; i >= 0; i-- {
		cand := strings.TrimSpace(parts[i])
		if cand == "" {
			continue
		}
		addr, err := netip.ParseAddr(cand)
		if err != nil || addr.Zone() != "" {
			continue
		}
		addr = addr.Unmap()
		if !fallback.IsValid() {
			fallback = addr
		}
		if isPublicIP(addr) {
			return addr, true
		}
	}
	if fallback.IsValid() {
		return fallback, true
	}
	return netip.Addr{}, false
}

func isPublicIP(addr netip.Addr) bool {
	return addr.IsGlobalUnicast() && !addr.IsPrivate() && !addr.IsLoopback() && !addr.IsLinkLocalUnicast() && !addr.IsLinkLocalMulticast()
}
