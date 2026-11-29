package gitlabci

import (
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type State string

const (
	StatePending  State = "pending"
	StateRunning  State = "running"
	StateSuccess  State = "success"
	StateFailed   State = "failed"
	StateCanceled State = "canceled"
)

// defaultHTTPClient impõe um timeout explícito para que chamadas ao GitLab nunca
// travem o job inteiro indefinidamente caso o servidor/proxy pare de responder.
var defaultHTTPClient = &http.Client{Timeout: 30 * time.Second}

// Client encapsula autenticação e URL base da API GitLab.
type Client struct {
	BaseURL   string // ex: "https://gitlab.com" (sem /api/v4)
	Token     string
	ProjectID string
	// Ref é a branch da pipeline que está reportando (ex: CI_COMMIT_REF_NAME).
	//
	// Sem ele o GitLab anexa cada status à pipeline MAIS RECENTE do SHA, e não à
	// que fez a chamada. Quando uma segunda pipeline nasce no mesmo commit no meio
	// de um build -- típico de um push em develop que também é head de uma MR --,
	// o status terminal vai para a pipeline nova e o `running` da original fica
	// órfão, sem ninguém para fechá-lo: a pipeline trava em "running" para sempre.
	// Informar o ref fixa os dois POSTs na mesma pipeline.
	Ref string
	// HTTPClient permite injetar um cliente HTTP customizado (útil em testes ou timeouts específicos).
	// Quando nil, usa defaultHTTPClient (timeout de 30s).
	HTTPClient *http.Client
}

func (c *Client) httpClient() *http.Client {
	if c.HTTPClient != nil {
		return c.HTTPClient
	}
	return defaultHTTPClient
}

func (c *Client) baseURL() string {
	return strings.TrimRight(c.BaseURL, "/")
}

func readErrorSnippet(r io.Reader) string {
	data, err := io.ReadAll(io.LimitReader(r, 1024))
	if err != nil {
		return ""
	}
	msg := strings.TrimSpace(string(data))
	if msg == "" {
		return ""
	}
	return ": " + msg
}

func drainBody(r io.Reader) {
	_, _ = io.Copy(io.Discard, io.LimitReader(r, 4096))
}

// SetCommitStatus envia POST /api/v4/projects/:id/statuses/:sha
func (c *Client) SetCommitStatus(sha string, state State, name, description string) error {
	endpoint := fmt.Sprintf("%s/api/v4/projects/%s/statuses/%s",
		c.baseURL(), url.PathEscape(c.ProjectID), url.PathEscape(sha))

	params := url.Values{}
	params.Set("state", string(state))
	params.Set("name", name)
	if c.Ref != "" {
		params.Set("ref", c.Ref)
	}
	if description != "" {
		params.Set("description", description)
	}

	req, err := http.NewRequest("POST", endpoint, strings.NewReader(params.Encode()))
	if err != nil {
		return fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("PRIVATE-TOKEN", c.Token)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := c.httpClient().Do(req)
	if err != nil {
		return fmt.Errorf("send request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("gitlab API returned status %d%s", resp.StatusCode, readErrorSnippet(resp.Body))
	}
	drainBody(resp.Body)
	return nil
}
