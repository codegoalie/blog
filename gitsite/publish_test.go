package main

import (
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// fakeNetlify implements the parts of the API that a digest deploy uses.
type fakeNetlify struct {
	t                *testing.T
	deploys          int
	digests          map[string]string
	uploaded         map[string]bool
	failUploads      bool
	rateLimitedPosts int
}

func (n *fakeNetlify) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer test-token" {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	reply := func(state string) {
		var required []string
		for _, sum := range n.digests {
			if !n.uploaded[sum] && !slices.Contains(required, sum) {
				required = append(required, sum)
			}
		}
		if state == "" {
			state = "prepared"
			if len(required) == 0 {
				state = "ready"
			}
		}
		_ = json.NewEncoder(w).Encode(deployment{ID: "d1", State: state, Required: required})
	}
	switch {
	case r.Method == http.MethodPost && r.URL.Path == "/sites/site/deploys":
		if n.rateLimitedPosts > 0 {
			n.rateLimitedPosts--
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		var body struct {
			Files map[string]string
			Async bool
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || !body.Async {
			n.t.Errorf("bad deploy request: %v", err)
		}
		n.deploys++
		n.digests, n.uploaded = body.Files, map[string]bool{}
		reply("preparing")
	case r.Method == http.MethodGet && r.URL.Path == "/sites/site/deploys/d1":
		reply("")
	case r.Method == http.MethodPut && strings.HasPrefix(r.URL.Path, "/deploys/d1/files/"):
		if n.failUploads {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		want, ok := n.digests[strings.TrimPrefix(r.URL.Path, "/deploys/d1/files")]
		data, _ := io.ReadAll(r.Body)
		sum := sha1.Sum(data)
		if got := hex.EncodeToString(sum[:]); !ok || got != want {
			n.t.Errorf("upload %s: digest %s, want %q", r.URL.Path, got, want)
		}
		n.uploaded[want] = true
	default:
		n.t.Errorf("unexpected request %s %s", r.Method, r.URL)
		w.WriteHeader(http.StatusNotFound)
	}
}

func TestPublish(t *testing.T) {
	f := newFixture(t)
	fake := &fakeNetlify{t: t, rateLimitedPosts: 1}
	srv := httptest.NewServer(fake)
	defer srv.Close()
	netlifyAPI, pollInterval, retryWait = srv.URL, 0, 0
	t.Setenv("NETLIFY_AUTH_TOKEN", "test-token")
	t.Setenv("NETLIFY_SITE_ID", "site")
	state := filepath.Join(t.TempDir(), "state")

	publish := func(wantErr bool, wantDeploys int) {
		t.Helper()
		err := run([]string{"publish", "-config", f.config, "-state", state})
		if (err != nil) != wantErr {
			t.Fatalf("publish error = %v", err)
		}
		if fake.deploys != wantDeploys {
			t.Fatalf("deploys = %d, want %d", fake.deploys, wantDeploys)
		}
	}
	push := func(refspec string) {
		gitCmd(t, f.src, "push", "-q", filepath.Join(f.root, "demo.git"), refspec)
	}

	publish(false, 1)
	for name, sum := range fake.digests {
		if !fake.uploaded[sum] {
			t.Errorf("not uploaded: %s", name)
		}
	}
	publish(false, 1) // unchanged

	// A branch that is not published does not cause a deploy.
	push("secret:other")
	publish(false, 1)

	gitCmd(t, f.src, "commit", "-q", "--allow-empty", "-m", "more")
	push("main")
	fake.failUploads = true
	publish(true, 2)
	fake.failUploads = false
	publish(false, 3) // the failed deploy was not recorded
	publish(false, 3)
}
