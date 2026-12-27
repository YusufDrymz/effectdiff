package runtime

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"syscall"
	"time"

	"github.com/YusufDrymz/effectdiff/internal/config"
)

var probeClient = &http.Client{
	Timeout:   probeTimeout,
	Transport: &http.Transport{DisableKeepAlives: true}, // no proxy, this is always local
	CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	},
}

// waitReady polls the service. With a ready path the answer has to be below 400,
// without one any HTTP answer will do.
func waitReady(ctx context.Context, inst *Instance, svc config.Service) error {
	target, err := readyURL(inst.URL, svc.Ready)
	if err != nil {
		return err
	}
	timeout := time.NewTimer(svc.ReadyTimeout)
	defer timeout.Stop()
	tick := time.NewTicker(probeInterval)
	defer tick.Stop()

	last := errors.New("no answer yet")
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-inst.Done():
			return errors.New("service exited before it was ready")
		case <-timeout.C:
			return fmt.Errorf("service was not ready after %s, last check: %w", svc.ReadyTimeout, last)
		case <-tick.C:
			if last = probe(ctx, target, svc.Ready != ""); last == nil {
				return nil
			}
		}
	}
}

func probe(ctx context.Context, target string, strict bool) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return err
	}
	res, err := probeClient.Do(req)
	if errors.Is(err, syscall.ECONNREFUSED) {
		return fmt.Errorf("nothing listens on %s", req.URL.Host)
	}
	if err != nil {
		return err
	}
	_ = res.Body.Close()
	if strict && res.StatusCode >= http.StatusBadRequest {
		return fmt.Errorf("GET %s returned %d", target, res.StatusCode)
	}
	return nil
}

func freePort() (int, error) {
	l, err := net.Listen("tcp", ":0")
	if err != nil {
		return 0, err
	}
	defer func() { _ = l.Close() }()
	return l.Addr().(*net.TCPAddr).Port, nil
}

func listening(port int) bool {
	c, err := net.DialTimeout("tcp", net.JoinHostPort("localhost", strconv.Itoa(port)), 500*time.Millisecond)
	if err != nil {
		return false
	}
	_ = c.Close()
	return true
}
