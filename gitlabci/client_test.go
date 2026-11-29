package gitlabci

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestSetCommitStatusEnviaNoCorpoENormalizaBaseURL(t *testing.T) {
	var gotMethod, gotPath, gotQuery, gotToken, gotContentType string
	var gotForm url.Values

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotPath = r.URL.Path
		gotQuery = r.URL.RawQuery
		gotToken = r.Header.Get("PRIVATE-TOKEN")
		gotContentType = r.Header.Get("Content-Type")
		body, _ := io.ReadAll(r.Body)
		gotForm, _ = url.ParseQuery(string(body))
		w.WriteHeader(http.StatusCreated)
	}))
	defer srv.Close()

	c := &Client{
		BaseURL:   srv.URL + "///",
		Token:     "tok-secreto",
		ProjectID: "basis/app",
		Ref:       "develop",
	}
	if err := c.SetCommitStatus("abc123", StateSuccess, "api: Build", "ok"); err != nil {
		t.Fatalf("erro inesperado: %v", err)
	}

	if gotMethod != "POST" {
		t.Errorf("método = %q, esperava POST", gotMethod)
	}
	if gotPath != "/api/v4/projects/basis/app/statuses/abc123" && gotPath != "/api/v4/projects/basis%2Fapp/statuses/abc123" {
		t.Errorf("path inesperado: %q", gotPath)
	}
	if gotQuery != "" {
		t.Errorf("não deveria enviar parâmetros na query string, recebeu %q", gotQuery)
	}
	if gotToken != "tok-secreto" {
		t.Errorf("PRIVATE-TOKEN = %q", gotToken)
	}
	if gotContentType != "application/x-www-form-urlencoded" {
		t.Errorf("Content-Type = %q", gotContentType)
	}
	if gotForm.Get("state") != "success" || gotForm.Get("name") != "api: Build" || gotForm.Get("ref") != "develop" || gotForm.Get("description") != "ok" {
		t.Errorf("form inesperado: %v", gotForm)
	}
}

func TestSetCommitStatusIncluiCorpoDoErro(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"message":"Cannot transition status"}`))
	}))
	defer srv.Close()

	c := &Client{BaseURL: srv.URL, Token: "x", ProjectID: "1"}
	err := c.SetCommitStatus("abc123", StateRunning, "api: Build", "")
	if err == nil {
		t.Fatal("esperava erro em HTTP 400")
	}
	if !strings.Contains(err.Error(), "Cannot transition status") {
		t.Errorf("erro deveria incluir trecho do corpo da resposta: %v", err)
	}
}

func TestUpsertMergeRequestNoteEnviaBodyNoPayloadEPaginaFindNote(t *testing.T) {
	var pagesVisited []string
	var putPath, putQuery, putBody string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case "GET":
			page := r.URL.Query().Get("page")
			pagesVisited = append(pagesVisited, page)
			if page == "1" {
				w.Header().Set("X-Next-Page", "2")
				_, _ = w.Write([]byte(`[{"id":10,"body":"comentário humano"}]`))
				return
			}
			_, _ = w.Write([]byte(`[{"id":42,"body":"<!-- daggerverse:published-images -->\nantigo"}]`))
		case "PUT":
			putPath = r.URL.Path
			putQuery = r.URL.RawQuery
			raw, _ := io.ReadAll(r.Body)
			vals, _ := url.ParseQuery(string(raw))
			putBody = vals.Get("body")
			w.WriteHeader(http.StatusOK)
		default:
			t.Errorf("método inesperado: %s", r.Method)
		}
	}))
	defer srv.Close()

	c := &Client{BaseURL: srv.URL, Token: "tok", ProjectID: "7"}
	longBody := strings.Repeat("imagem-publicada\n", 1000)
	if err := c.UpsertMergeRequestNote(99, PublishedImagesMarker, longBody); err != nil {
		t.Fatalf("erro inesperado: %v", err)
	}

	if strings.Join(pagesVisited, ",") != "1,2" {
		t.Errorf("esperava paginar 1,2; visitou %v", pagesVisited)
	}
	if putPath != "/api/v4/projects/7/merge_requests/99/notes/42" {
		t.Errorf("PUT path inesperado: %q", putPath)
	}
	if putQuery != "" {
		t.Errorf("body não pode ir na query string, recebeu query=%q", putQuery)
	}
	if !strings.HasPrefix(putBody, PublishedImagesMarker+"\n") || !strings.Contains(putBody, longBody) {
		t.Errorf("body enviado no PUT não confere (len=%d)", len(putBody))
	}
}

func TestUpsertMergeRequestNoteRejeitaMarkerVazio(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Fatalf("não deveria chamar o GitLab com marker vazio")
	}))
	defer srv.Close()

	c := &Client{BaseURL: srv.URL, Token: "tok", ProjectID: "7"}
	if err := c.UpsertMergeRequestNote(99, "   ", "oi"); err == nil {
		t.Fatal("esperava erro ao passar marker vazio")
	}
}

func TestClientRespeitaTimeout(t *testing.T) {
	block := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-block
	}))
	defer func() {
		close(block)
		srv.Close()
	}()

	c := &Client{
		BaseURL:    srv.URL,
		Token:      "tok",
		ProjectID:  "7",
		HTTPClient: &http.Client{Timeout: 50 * time.Millisecond},
	}
	err := c.SetCommitStatus("abc", StateRunning, "job", "")
	if err == nil {
		t.Fatal("esperava erro de timeout")
	}
}
