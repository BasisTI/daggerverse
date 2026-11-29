package gitlabci

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// Marcadores das notas escritas por nós: comentários HTML invisíveis que identificam a nota.
//
// São o que permite EDITAR a nota existente em vez de empilhar uma nova a cada execução, do mesmo
// jeito que o SonarQube faz: reexecutar o job atualiza o mesmo comentário.
//
// Um marcador por ASSUNTO. Uma MR recebe notas de origens diferentes -- as imagens publicadas no
// merge, o relatório de qualidade a cada push -- e elas convivem: com marcador único a segunda
// sobrescreveria a primeira.
const (
	PublishedImagesMarker = "<!-- daggerverse:published-images -->"
	PromotedImagesMarker  = "<!-- daggerverse:promoted-images -->"
	QualityReportMarker   = "<!-- daggerverse:quality-report -->"
)

// maxNotePages limita a paginação em findNote contra respostas malformadas de proxy/servidor.
const maxNotePages = 50

// MergeRequestsForCommit lista os IIDs das merge requests associadas a um commit.
//
// GET /projects/:id/repository/commits/:sha/merge_requests
//
// O job de publish roda num push para develop, já depois do merge, então não há
// CI_MERGE_REQUEST_IID no ambiente -- a MR precisa ser descoberta a partir do commit. O GitLab
// casa tanto pelo merge commit quanto pelo commit de squash. Um push direto na branch, sem MR
// nenhuma, devolve lista vazia, e aí não há onde comentar.
func (c *Client) MergeRequestsForCommit(sha string) ([]int, error) {
	endpoint := fmt.Sprintf("%s/api/v4/projects/%s/repository/commits/%s/merge_requests",
		c.baseURL(), url.PathEscape(c.ProjectID), url.PathEscape(sha))

	var payload []struct {
		IID   int    `json:"iid"`
		State string `json:"state"`
	}
	if _, err := c.doRequest("GET", endpoint, "", nil, &payload); err != nil {
		return nil, err
	}

	iids := make([]int, 0, len(payload))
	for _, mr := range payload {
		iids = append(iids, mr.IID)
	}
	return iids, nil
}

// UpsertMergeRequestNote publica um comentário na MR, ou atualiza o que já escrevemos antes.
//
// O corpo recebe o marker prefixado; é por ele que a nota anterior é reconhecida numa reexecução.
// Sem isso, cada rerun do job deixaria mais um comentário na MR.
func (c *Client) UpsertMergeRequestNote(iid int, marker, body string) error {
	if strings.TrimSpace(marker) == "" {
		return fmt.Errorf("marker não pode ser vazio")
	}

	body = marker + "\n" + body

	noteID, err := c.findNote(iid, marker)
	if err != nil {
		return err
	}

	params := url.Values{}
	params.Set("body", body)

	method, endpoint := "POST", fmt.Sprintf("%s/api/v4/projects/%s/merge_requests/%d/notes",
		c.baseURL(), url.PathEscape(c.ProjectID), iid)
	if noteID != 0 {
		method, endpoint = "PUT", fmt.Sprintf("%s/api/v4/projects/%s/merge_requests/%d/notes/%d",
			c.baseURL(), url.PathEscape(c.ProjectID), iid, noteID)
	}

	_, err = c.doRequest(method, endpoint, "application/x-www-form-urlencoded", strings.NewReader(params.Encode()), nil)
	return err
}

// findNote devolve o ID da nota marcada com marker, ou 0 se ainda não existe.
// Percorre todas as páginas seguindo o cabeçalho X-Next-Page do GitLab, pois
// system notes (pushes, labels, aprovações) compartilham a mesma listagem paginada.
func (c *Client) findNote(iid int, marker string) (int, error) {
	page := "1"
	for i := 0; i < maxNotePages && page != ""; i++ {
		endpoint := fmt.Sprintf("%s/api/v4/projects/%s/merge_requests/%d/notes?per_page=100&page=%s",
			c.baseURL(), url.PathEscape(c.ProjectID), iid, url.QueryEscape(page))

		var notes []struct {
			ID   int    `json:"id"`
			Body string `json:"body"`
		}
		header, err := c.doRequest("GET", endpoint, "", nil, &notes)
		if err != nil {
			return 0, err
		}

		for _, n := range notes {
			if strings.Contains(n.Body, marker) {
				return n.ID, nil
			}
		}

		nextPage := strings.TrimSpace(header.Get("X-Next-Page"))
		if nextPage == "" || nextPage == page {
			break
		}
		page = nextPage
	}
	return 0, nil
}

// doRequest executa a requisição autenticada, opcionalmente com corpo e Content-Type,
// decodificando a resposta JSON em out quando não-nil. Devolve os headers da resposta.
func (c *Client) doRequest(method, endpoint, contentType string, body io.Reader, out any) (http.Header, error) {
	req, err := http.NewRequest(method, endpoint, body)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("PRIVATE-TOKEN", c.Token)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}

	resp, err := c.httpClient().Do(req)
	if err != nil {
		return nil, fmt.Errorf("send request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("gitlab API returned status %d%s", resp.StatusCode, readErrorSnippet(resp.Body))
	}
	if out == nil {
		drainBody(resp.Body)
		return resp.Header, nil
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		return nil, fmt.Errorf("decode response: %w", err)
	}
	return resp.Header, nil
}
