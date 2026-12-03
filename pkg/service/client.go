package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/intentd/once"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/intentd/once/pkg/claim"
)

// ErrNotHolder is a renew, done or fail the server refused: the caller no
// longer holds the claim.
var ErrNotHolder = errors.New("not the holder of this claim")

// Client calls once at URL, sending the token Token returns on every call.
type Client struct {
	URL   string
	Token func() (string, error)
	HTTP  *http.Client
}

// Client is one of the two that keep claims for once.Run.
var _ once.Claims = (*Client)(nil)

// Claim asks to run the work name for version, as holder ("" lets the
// server take the pod from the token). An empty version lets the server work
// one out from the caller's pod; the answer's Version is the one it used.
func (c *Client) Claim(ctx context.Context, name, version, holder string, backoffLimit *int) (claim.Result, error) {
	q := url.Values{}
	if version != "" {
		q.Set("version", version)
	}
	if holder != "" {
		q.Set("holder", holder)
	}
	if backoffLimit != nil {
		q.Set("backoffLimit", strconv.Itoa(*backoffLimit))
	}
	var out claim.Result
	err := c.do(ctx, http.MethodPost, "/v1/claims/"+url.PathEscape(name)+"?"+q.Encode(), nil, &out)
	return out, err
}

// Get is where the work name for version stands; with wait > 0 the server
// holds the answer until it is no longer running, or wait ends.
func (c *Client) Get(ctx context.Context, name, version string, wait time.Duration) (claim.Result, error) {
	q := url.Values{"version": {version}}
	if wait > 0 {
		q.Set("wait", wait.String())
	}
	var out claim.Result
	err := c.do(ctx, http.MethodGet, "/v1/claims/"+url.PathEscape(name)+"?"+q.Encode(), nil, &out)
	return out, err
}

// Renew is the holder's heartbeat.
func (c *Client) Renew(ctx context.Context, name, version, token string) error {
	return c.holder(ctx, "renew", name, version, token)
}

// Done ends the claim: the work succeeded.
func (c *Client) Done(ctx context.Context, name, version, token string) error {
	return c.holder(ctx, "done", name, version, token)
}

// Fail ends the claim: the work failed, and the next caller retries.
func (c *Client) Fail(ctx context.Context, name, version, token string) error {
	return c.holder(ctx, "fail", name, version, token)
}

func (c *Client) holder(ctx context.Context, act, name, version, token string) error {
	body, _ := json.Marshal(HolderRequest{Version: version, Token: token})
	return c.do(ctx, http.MethodPost, "/v1/claims/"+url.PathEscape(name)+"/"+act, body, nil)
}

// do sends one request with the caller's token and decodes out from a 2xx.
func (c *Client) do(ctx context.Context, method, path string, body []byte, out any) error {
	token, err := c.Token()
	if err != nil {
		return fmt.Errorf("reading the service account token: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.URL+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	hc := c.HTTP
	if hc == nil {
		hc = http.DefaultClient
	}
	resp, err := hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	if resp.StatusCode == http.StatusConflict {
		return ErrNotHolder
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		var e struct{ Error string }
		_ = json.Unmarshal(data, &e)
		return fmt.Errorf("%s %s: %s: %s", method, path, resp.Status, e.Error)
	}
	if out != nil && len(data) > 0 {
		return json.Unmarshal(data, out)
	}
	return nil
}
