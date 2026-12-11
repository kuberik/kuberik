package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/crane"
)

// remotes are the calls check makes outside the clusters. All are read-only.
type remotes struct {
	github    githubAPI
	dashboard func(ctx context.Context, url string) dashboardProbe
	tags      func(ctx context.Context, image string) ([]string, error)
}

func defaultRemotes() remotes {
	return remotes{
		github:    githubAPI{base: "https://api.github.com", client: &http.Client{Timeout: 10 * time.Second}},
		dashboard: probeDashboard,
		tags: func(ctx context.Context, image string) ([]string, error) {
			return crane.ListTags(image, crane.WithContext(ctx), crane.WithAuthFromKeychain(authn.DefaultKeychain))
		},
	}
}

// githubAPI reads one repository with a token: GET /repos/{owner}/{repo}.
type githubAPI struct {
	base   string
	client *http.Client
}

// githubAccess is what a token can do on one repository.
type githubAccess struct {
	// status is the HTTP status of GET /repos/{project}.
	status int
	// scopes is the X-OAuth-Scopes header; nil when absent (fine-grained
	// tokens and GitHub App tokens send none).
	scopes *string
}

func (g githubAPI) repo(ctx context.Context, token, project string) (githubAccess, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, g.base+"/repos/"+project, nil)
	if err != nil {
		return githubAccess{}, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := g.client.Do(req)
	if err != nil {
		return githubAccess{}, err
	}
	defer resp.Body.Close()
	a := githubAccess{status: resp.StatusCode}
	if v, ok := resp.Header["X-Oauth-Scopes"]; ok {
		s := strings.Join(v, ",")
		a.scopes = &s
	}
	return a, nil
}

// canWriteDeployments reports whether classic token scopes allow creating
// deployments. ok is false when the token sends no scopes (fine-grained or
// App token), where only a write would tell.
func (a githubAccess) canWriteDeployments() (can, ok bool) {
	if a.scopes == nil {
		return false, false
	}
	for _, s := range strings.Split(*a.scopes, ",") {
		if s = strings.TrimSpace(s); s == "repo" || s == "repo_deployment" {
			return true, true
		}
	}
	return false, true
}

// dashboardProbe is the result of GET <url>/api/cluster with TLS verified.
type dashboardProbe struct {
	// err is nil when the dashboard answered over valid TLS.
	err error
	// name is the cluster name the dashboard reports ("" if it did not say,
	// e.g. the endpoint needs sign-in).
	name string
	// expires is the leaf certificate's NotAfter.
	expires time.Time
}

func probeDashboard(ctx context.Context, url string) dashboardProbe {
	client := &http.Client{Timeout: 10 * time.Second}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimSuffix(url, "/")+"/api/cluster", nil)
	if err != nil {
		return dashboardProbe{err: err}
	}
	resp, err := client.Do(req)
	if err != nil {
		return dashboardProbe{err: describeTLSError(err)}
	}
	defer resp.Body.Close()
	p := dashboardProbe{}
	if resp.TLS != nil && len(resp.TLS.PeerCertificates) > 0 {
		p.expires = resp.TLS.PeerCertificates[0].NotAfter
	}
	if resp.StatusCode == http.StatusOK {
		var body struct {
			Name string `json:"name"`
		}
		if json.NewDecoder(resp.Body).Decode(&body) == nil {
			p.name = body.Name
		}
	} else if resp.StatusCode >= 500 {
		p.err = fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return p
}

// describeTLSError turns a transport error into the short reason a person
// can act on.
func describeTLSError(err error) error {
	var inv x509.CertificateInvalidError
	var unk x509.UnknownAuthorityError
	var host x509.HostnameError
	var rec tls.RecordHeaderError
	switch {
	case errors.As(err, &inv) && inv.Reason == x509.Expired:
		return errors.New("TLS certificate expired")
	case errors.As(err, &unk):
		return errors.New("TLS certificate signed by an unknown authority")
	case errors.As(err, &host):
		return fmt.Errorf("TLS certificate is not valid for %s", host.Host)
	case errors.As(err, &rec) || strings.Contains(err.Error(), "HTTP response to HTTPS client"):
		return errors.New("not serving TLS")
	case errors.Is(err, context.DeadlineExceeded) || strings.Contains(err.Error(), "Client.Timeout"):
		return errors.New("timed out")
	}
	msg := err.Error()
	if i := strings.LastIndex(msg, ": "); i >= 0 {
		msg = msg[i+2:]
	}
	return errors.New(msg)
}
