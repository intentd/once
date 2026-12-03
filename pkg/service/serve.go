package service

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// DefaultPort is where once serves when no port is given.
const DefaultPort = "1111"

// Address turns a port as written (1111, :1111, or host:1111) into the
// address to listen on. Empty is DefaultPort.
func Address(port string) (string, error) {
	if port == "" {
		port = DefaultPort
	}
	host, p := "", port
	if i := strings.LastIndex(port, ":"); i >= 0 {
		host, p = port[:i], port[i+1:]
	}
	n, err := strconv.Atoi(p)
	if err != nil || n < 1 || n > 65535 {
		return "", fmt.Errorf("port %q: a number from 1 to 65535, like 1111", port)
	}
	return host + ":" + strconv.Itoa(n), nil
}

// Serve runs the API on s.Addr until ctx ends, then stops gracefully.
func (s *Server) Serve(ctx context.Context) error {
	srv := &http.Server{Addr: s.Addr, Handler: s.Handler(), ReadHeaderTimeout: 10 * time.Second}
	errc := make(chan error, 1)
	go func() { errc <- srv.ListenAndServe() }()
	fmt.Printf("once: serving on %s (claims last %s without a renewal)\n", s.Addr, s.TTL)

	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}

	shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdown); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
