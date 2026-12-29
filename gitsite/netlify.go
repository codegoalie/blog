package main

// Deploys with Netlify's file digest method:
// https://docs.netlify.com/api/get-started/#deploy-with-the-api

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	maxAttempts  = 5
	maxRetryWait = 90 * time.Second
)

var (
	netlifyAPI   = "https://api.netlify.com/api/v1"
	pollInterval = 3 * time.Second
	retryWait    = 2 * time.Second // doubled on each attempt
)

type netlify struct {
	token string
	http  *http.Client
}

func newNetlify(token string) *netlify {
	return &netlify{token: token, http: &http.Client{Timeout: 5 * time.Minute}}
}

type deployment struct {
	ID       string   `json:"id"`
	State    string   `json:"state"`
	Required []string `json:"required"`
	Error    string   `json:"error_message"`
}

// deploy uploads dir as the site's new production deploy and waits until it is
// ready.
func (n *netlify) deploy(ctx context.Context, siteID, dir string) (string, error) {
	digests := map[string]string{} // "/path" -> sha1
	bySum := map[string]string{}   // sha1 -> "/path"
	err := filepath.WalkDir(dir, func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(name)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, name)
		if err != nil {
			return err
		}
		sum := sha1.Sum(data)
		p := "/" + filepath.ToSlash(rel)
		digests[p] = hex.EncodeToString(sum[:])
		bySum[digests[p]] = p
		return nil
	})
	if err != nil {
		return "", err
	}

	// async, because the API cuts off requests after 30 seconds.
	body, err := json.Marshal(map[string]any{"files": digests, "async": true})
	if err != nil {
		return "", err
	}
	var d deployment
	if err := n.call(ctx, http.MethodPost, "/sites/"+url.PathEscape(siteID)+"/deploys", "application/json", body, &d); err != nil {
		return "", err
	}
	if d.ID == "" {
		return "", errors.New("no deploy id in response")
	}
	status := "/sites/" + url.PathEscape(siteID) + "/deploys/" + url.PathEscape(d.ID)
	if err := n.wait(ctx, status, &d, "prepared", "uploading", "uploaded", "ready"); err != nil {
		return "", err
	}

	for _, sum := range d.Required {
		p, ok := bySum[sum]
		if !ok {
			return "", fmt.Errorf("netlify asked for unknown file %s", sum)
		}
		data, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(p)))
		if err != nil {
			return "", err
		}
		target := "/deploys/" + url.PathEscape(d.ID) + "/files/" + escapePath(strings.TrimPrefix(p, "/"))
		if err := n.call(ctx, http.MethodPut, target, "application/octet-stream", data, nil); err != nil {
			return "", fmt.Errorf("upload %s: %w", p, err)
		}
	}
	return d.ID, n.wait(ctx, status, &d, "ready")
}

// wait polls the deploy until it reaches one of the states.
func (n *netlify) wait(ctx context.Context, path string, d *deployment, states ...string) error {
	for {
		var next deployment
		if err := n.call(ctx, http.MethodGet, path, "", nil, &next); err != nil {
			return err
		}
		*d = next
		for _, s := range states {
			if d.State == s {
				return nil
			}
		}
		if d.State == "error" {
			return fmt.Errorf("deploy %s failed: %s", d.ID, d.Error)
		}
		if err := sleep(ctx, pollInterval); err != nil {
			return fmt.Errorf("deploy %s still %q: %w", d.ID, d.State, err)
		}
	}
}

// call makes one API request, retrying rate limits and server errors. Errors
// never include request headers, so the token is not logged.
func (n *netlify) call(ctx context.Context, method, path, contentType string, body []byte, into any) error {
	wait := retryWait
	for attempt := 1; ; attempt++ {
		req, err := http.NewRequestWithContext(ctx, method, netlifyAPI+path, bytes.NewReader(body))
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", "Bearer "+n.token)
		req.Header.Set("User-Agent", "gitsite")
		if contentType != "" {
			req.Header.Set("Content-Type", contentType)
		}
		res, err := n.http.Do(req)
		if err != nil {
			return err
		}
		data, err := io.ReadAll(io.LimitReader(res.Body, 32<<20))
		res.Body.Close()
		if err != nil {
			return err
		}
		if res.StatusCode/100 == 2 {
			if into == nil {
				return nil
			}
			return json.Unmarshal(data, into)
		}
		retryable := res.StatusCode == http.StatusTooManyRequests || res.StatusCode >= 500
		if !retryable || attempt == maxAttempts {
			return fmt.Errorf("%s %s: %s: %.300s", method, path, res.Status, data)
		}
		delay := wait
		if s, err := strconv.Atoi(res.Header.Get("Retry-After")); err == nil {
			delay = time.Duration(s) * time.Second
		} else if reset, err := strconv.ParseInt(res.Header.Get("X-RateLimit-Reset"), 10, 64); err == nil &&
			res.StatusCode == http.StatusTooManyRequests {
			delay = time.Until(time.Unix(reset, 0))
		}
		if err := sleep(ctx, min(max(delay, retryWait), maxRetryWait)); err != nil {
			return err
		}
		wait *= 2
	}
}

func sleep(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}
