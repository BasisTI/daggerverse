// Módulo de utilitários Git para orchestrators de CI/CD.
//
// Fornece funções reutilizáveis para detecção de mudanças e consulta de commits,
// permitindo que orchestrators de diferentes projetos compartilhem a mesma lógica.
package main

import (
	"context"
	"dagger/orchestrator-utils/internal/dagger"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	toml "github.com/pelletier/go-toml/v2"
)

// OrchestratorUtils fornece utilitários Git para pipelines de CI/CD.
type OrchestratorUtils struct{}

// RepoRoot é o path que significa "o projeto é a raiz do repositório".
//
// Espelha pipeline.RepoRoot; é uma constante e não um import porque este módulo Dagger não
// depende da lib pipeline.
const RepoRoot = "."

// GetChangedProjects retorna os nomes dos projetos que tiveram mudanças
// comparando a branch atual com a branch base.
//
// projectPathsJson deve ser um JSON no formato {"nome":"path",...}
// mapeando nomes de projeto aos seus paths no repositório.
func (u *OrchestratorUtils) GetChangedProjects(
	ctx context.Context,
	// Diretório raiz do repositório Git.
	source *dagger.Directory,
	// Branch base para comparação (ex: "origin/develop").
	baseBranch string,
	// JSON com mapeamento nome->path dos projetos. Ex: {"backend":"backend","frontend":"frontend"}
	projectPathsJson string,
) ([]string, error) {
	var projectPaths map[string]string
	if err := json.Unmarshal([]byte(projectPathsJson), &projectPaths); err != nil {
		return nil, err
	}

	output, err := dag.Container().From("alpine/git:v2.54.1").
		WithWorkdir("/src").WithDirectory("/src", source).
		WithExec([]string{"git", "config", "--global", "--add", "safe.directory", "/src"}).
		WithExec([]string{"git", "diff", "--name-only", baseBranch + "...HEAD"}).
		Stdout(ctx)
	if err != nil {
		return nil, err
	}

	return matchChangedProjects(strings.Split(strings.TrimSpace(output), "\n"), projectPaths), nil
}

// matchChangedProjects casa os arquivos alterados contra os paths dos projetos.
//
// RepoRoot (".") casa qualquer arquivo: é o path de um projeto que ocupa a raiz do repositório,
// como um app Maven de módulo único. O prefixo literal não serviria -- `git diff --name-only`
// devolve `pom.xml`, e não `./pom.xml`, de modo que um target na raiz nunca seria detectado e a
// pipeline terminaria com "nenhuma mudança detectada" a cada commit.
func matchChangedProjects(files []string, projectPaths map[string]string) []string {
	affected := make(map[string]bool)
	for _, file := range files {
		if file == "" {
			continue
		}
		for name, path := range projectPaths {
			p := strings.Trim(path, "/")
			if path == RepoRoot || p == "" || file == p || strings.HasPrefix(file, p+"/") {
				affected[name] = true
			}
		}
	}

	list := make([]string, 0, len(affected))
	for k := range affected {
		list = append(list, k)
	}
	slices.Sort(list)
	return list
}

// GetLastCommitSha retorna o SHA do último commit que alterou QUALQUER um dos
// paths especificados, ignorando commits automáticos de CI e commits de bump de
// versão.
//
// Recebe uma lista, e não um path só, porque um target pode ser reconstruído por
// commits que não tocam o próprio diretório: são os extra-trigger-paths. Resolver
// a imagem por um subconjunto dos paths que a constroem faz o `sha-` apontar para
// um build anterior — foi assim que o lightdash-content foi promovido com uma
// versão defasada.
func (u *OrchestratorUtils) GetLastCommitSha(
	ctx context.Context,
	// Diretório raiz do repositório Git.
	source *dagger.Directory,
	// Paths do projeto no repositório (path efetivo + extra-trigger-paths).
	paths []string,
	// Ref Git a partir da qual buscar (ex: "origin/develop"). Se vazio, usa HEAD.
	// +optional
	ref string,
) (string, error) {
	args := []string{"git", "log", "-n", "1", "--first-parent", "--pretty=format:%H",
		"--grep=^\\[skip ci\\]", "--grep=^Bump versão para ", "--invert-grep"}

	// Se um ref foi especificado, usá-lo como ponto de partida em vez de HEAD
	if ref != "" {
		args = append(args, ref)
	}

	args = append(args, "--")
	args = append(args, paths...)

	out, err := dag.Container().From("alpine/git:v2.54.1").
		WithWorkdir("/src").WithDirectory("/src", source).
		WithExec([]string{"git", "config", "--global", "--add", "safe.directory", "/src"}).
		WithExec(args).
		Stdout(ctx)
	return strings.TrimSpace(out), err
}

// TagWithVersion aplica a tag de versão (CalVer) em bloco paralelo sobre todas as
// imagens publicadas na Fase 1 (com tag sha-{commitSha}) e devolve a lista de
// referências com a nova tag (uma por linha, preservando a ordem).
//
// Aplicar todas as tags em paralelo reduz a janela de publicação para ~100-200ms
// (operação server-side de manifesto, sem upload de layers), evitando implantações
// parciais no ArgoCD Image Updater.
// +cache="never"
func (u *OrchestratorUtils) TagWithVersion(
	ctx context.Context,
	// Imagens publicadas na Fase 1 (uma por linha, formato: registry/path:sha-...[@sha256:...]).
	shaImages string,
	// Versão (tag) a aplicar em bloco (ex: "2026.11.29.1").
	version string,
	// Usuário para autenticação no registry.
	registryUser string,
	// Senha para autenticação no registry.
	registryPass *dagger.Secret,
) (string, error) {
	version = strings.TrimSpace(version)
	if version == "" {
		return "", fmt.Errorf("version é obrigatório")
	}

	var refs []string
	for _, line := range strings.Split(strings.TrimSpace(shaImages), "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			refs = append(refs, line)
		}
	}
	if len(refs) == 0 {
		return "", nil
	}

	crane := dag.Container().From("gcr.io/go-containerregistry/crane:debug").
		WithEnvVariable("CACHE_BUSTER", time.Now().Format(time.RFC3339Nano))

	seenRegistries := make(map[string]bool)
	for _, imageRef := range refs {
		registry := strings.SplitN(imageRef, "/", 2)[0]
		if !seenRegistries[registry] {
			seenRegistries[registry] = true
			crane = craneLogin(crane, registry, registryUser, registryPass)
		}
	}

	tagged := make([]string, len(refs))
	errs := make([]error, len(refs))
	var wg sync.WaitGroup
	for i, imageRef := range refs {
		wg.Add(1)
		go func(idx int, ref string) {
			defer wg.Done()
			fmt.Printf("🏷️  Tagging %s as %s\n", ref, version)
			if _, err := crane.WithExec([]string{"crane", "tag", ref, version}).Sync(ctx); err != nil {
				errs[idx] = fmt.Errorf("failed to tag %s as %s: %w", ref, version, err)
				return
			}
			tagged[idx] = replaceImageTag(ref, version)
		}(i, imageRef)
	}
	wg.Wait()

	for _, err := range errs {
		if err != nil {
			return "", err
		}
	}

	var out strings.Builder
	for _, ref := range tagged {
		out.WriteString(ref + "\n")
	}
	return out.String(), nil
}

// replaceImageTag substitui a tag (e eventual @sha256:digest) de uma ref OCI por newTag.
func replaceImageTag(ref, newTag string) string {
	noDigest := ref
	if at := strings.Index(noDigest, "@"); at >= 0 {
		noDigest = noDigest[:at]
	}
	if colon := strings.LastIndex(noDigest, ":"); colon > strings.LastIndex(noDigest, "/") {
		noDigest = noDigest[:colon]
	}
	return noDigest + ":" + newTag
}

// TagWithSha adiciona uma tag sha-{commitSha} a cada imagem publicada.
// publishedImages contém uma imagem por linha no formato retornado por Publish
// (ex: registry/path:tag@sha256:...).
// +cache="never"
func (u *OrchestratorUtils) TagWithSha(
	ctx context.Context,
	// Imagens publicadas (uma por linha, formato: registry/path:tag@sha256:...)
	publishedImages string,
	// SHA completo do commit
	commitSha string,
	// Usuário para autenticação no registry.
	registryUser string,
	// Senha para autenticação no registry.
	registryPass *dagger.Secret,
) error {
	lines := strings.Split(strings.TrimSpace(publishedImages), "\n")

	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}

		imageRef := line
		registry := strings.SplitN(imageRef, "/", 2)[0]
		shaTag := "sha-" + commitSha

		fmt.Printf("🏷️  Tagging %s as %s\n", imageRef, shaTag)

		crane := dag.Container().From("gcr.io/go-containerregistry/crane:debug").
			WithEnvVariable("CACHE_BUSTER", time.Now().Format(time.RFC3339Nano))
		crane = craneLogin(crane, registry, registryUser, registryPass).
			WithExec([]string{"crane", "tag", imageRef, shaTag})

		_, err := crane.Sync(ctx)
		if err != nil {
			return fmt.Errorf("failed to tag %s: %w", imageRef, err)
		}
	}
	return nil
}

// CheckImages verifica se todas as imagens de um projeto existem no registry
// usando a tag sha-{lastCommitSha} de cada subprojeto.
//
// projectImagesJson mapeia "caminho_imagem_no_registry" -> "path_no_repo".
// Ex: {"licitacao/admin_backend":"admin_backend"}
// +cache="never"
func (u *OrchestratorUtils) CheckImages(
	ctx context.Context,
	// Diretório raiz do repositório Git.
	source *dagger.Directory,
	// JSON {"imagem_no_registry":"repo_path"}
	projectImagesJson string,
	// URL do registry Docker.
	registry string,
	// Usuário para autenticação no registry.
	// +optional
	registryUser string,
	// Senha para autenticação no registry.
	// +optional
	registryPass *dagger.Secret,
	// Ref Git da branch onde as imagens foram construídas (ex: "origin/develop").
	// Se vazio, busca a partir de HEAD.
	// +optional
	buildBranch string,
) error {
	if (registryUser != "") != (registryPass != nil) {
		return fmt.Errorf("credencial de registry incompleta: informe registryUser e registryPass juntos")
	}

	projectImages, err := parseProjectImages(projectImagesJson)
	if err != nil {
		return err
	}

	crane := dag.Container().From("gcr.io/go-containerregistry/crane:debug")
	if registryUser != "" && registryPass != nil {
		crane = craneLogin(crane, registry, registryUser, registryPass)
	}

	var missing []string
	for _, imagePath := range sortedKeys(projectImages) {
		repoPaths := projectImages[imagePath]
		lastSha, err := u.GetLastCommitSha(ctx, source, repoPaths, buildBranch)
		if err != nil {
			return fmt.Errorf("failed to get last commit SHA for %v: %w", repoPaths, err)
		}
		if lastSha == "" {
			return fmt.Errorf("nenhum commit encontrado para %v em %q — verifique se o target já foi commitado na branch ou se GIT_DEPTH é suficiente", repoPaths, buildBranch)
		}

		tag := fmt.Sprintf("%s/%s:sha-%s", registry, imagePath, lastSha)
		fmt.Printf("🔎 Verificando existência: %s\n", tag)

		found, fatalErr := waitForImage(ctx, crane, tag, waitTimeout)
		if fatalErr != nil {
			return fmt.Errorf("erro ao consultar registry para %s: %w", tag, fatalErr)
		}
		if !found {
			fmt.Printf("❌ Faltante: %s\n", tag)
			missing = append(missing, imagePath)
		}
	}

	if len(missing) > 0 {
		return fmt.Errorf("imagens não encontradas para: %v — verifique a pipeline de develop", missing)
	}
	return nil
}

// waitTimeout é quanto tempo o check-images espera uma imagem aparecer antes de
// considerá-la faltante.
//
// A pipeline de merge request de develop→main dispara junto com a pipeline de
// build de develop — na prática com segundos de diferença — então conferir o
// registry imediatamente reprova imagens que ainda estão sendo construídas. Isso
// já produziu vermelho em MR cujo build terminou logo depois.
const waitTimeout = 10 * time.Minute

// isFatalRegistryError distingue erros definitivos (autenticação, permissão, DNS, TLS)
// de "manifest/tag ainda não encontrada", evitando travar 10 min por imagem em erro de credencial.
func isFatalRegistryError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	var execErr *dagger.ExecError
	if errors.As(err, &execErr) {
		msg += " " + strings.ToLower(execErr.Stderr)
	}
	for _, marker := range []string{
		"unauthorized", "denied", "401", "403",
		"no such host", "x509:", "tls:", "connection refused",
	} {
		if strings.Contains(msg, marker) {
			return true
		}
	}
	return false
}

// waitForImage devolve (true, nil) assim que a tag existir, (false, nil) se o tempo acabar,
// ou (false, err) imediatamente em erros fatais de autenticação/rede/TLS.
func waitForImage(ctx context.Context, crane *dagger.Container, tag string, timeout time.Duration) (bool, error) {
	const interval = 20 * time.Second

	deadline := time.Now().Add(timeout)
	for attempt := 1; ; attempt++ {
		// O cache buster é obrigatório: sem ele o Dagger reaproveita o resultado do
		// `crane manifest` anterior e a espera nunca observaria a imagem aparecer.
		_, err := crane.
			WithEnvVariable("CACHE_BUSTER", time.Now().Format(time.RFC3339Nano)).
			WithExec([]string{"crane", "manifest", tag}).Sync(ctx)
		if err == nil {
			return true, nil
		}
		if isFatalRegistryError(err) {
			return false, err
		}
		if time.Now().Add(interval).After(deadline) {
			return false, nil
		}
		if attempt == 1 {
			fmt.Printf("⏳ Ainda não publicada, aguardando até %s: %s\n", timeout, tag)
		}
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case <-time.After(interval):
		}
	}
}

// parseProjectImages lê o mapa imagem -> paths de trigger.
func parseProjectImages(projectImagesJson string) (map[string][]string, error) {
	var images map[string][]string
	if err := json.Unmarshal([]byte(projectImagesJson), &images); err != nil {
		return nil, fmt.Errorf("failed to parse projectImagesJson: %w", err)
	}
	return images, nil
}

// sortedKeys dá ordem estável ao log: iterar o mapa direto embaralha as imagens
// a cada execução e atrapalha comparar dois jobs.
func sortedKeys(m map[string][]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

// CommitAndPush commits specified files and pushes to a remote branch.
//
// O push usa ci.skip para não disparar uma pipeline de branch pelo commit de
// bump, que só mexe em arquivo de versão.
//
// Atenção ao alcance disso: o ci.skip suprime TODA pipeline daquele push,
// inclusive a de merge request. Quando existe uma MR aberta de develop→main, o
// commit de bump vira o head da MR e não roda job nenhum — a pipeline aparece
// como `skipped`, o que não bloqueia o merge. É por isso que o check-images
// também roda na pipeline de main, antes do promote.
// +cache="never"
func (u *OrchestratorUtils) CommitAndPush(
	ctx context.Context,
	// Diretório raiz do repositório Git com as alterações.
	source *dagger.Directory,
	// Arquivos a commitar (ex: ["odoo-modules.yaml", "addons/rh_basis/__manifest__.py"]).
	files []string,
	// Mensagem do commit.
	message string,
	// Branch de destino para o push.
	branch string,
	// URL limpa do remote Git sem credenciais (ex: https://gitlab.com/org/repo.git).
	remoteUrl string,
	// Token de autenticação Git para push.
	// +optional
	gitToken *dagger.Secret,
) error {
	if len(files) == 0 {
		fmt.Println("CommitAndPush: nenhum arquivo especificado, pulando")
		return nil
	}
	if err := validateCleanRemoteURL(remoteUrl); err != nil {
		return err
	}

	git := dag.Container().From("alpine/git:v2.54.1").
		WithEnvVariable("GIT_SSL_CAINFO", "/etc/ssl/certs/ca-certificates.crt").
		WithEnvVariable("CACHE_BUSTER", time.Now().Format(time.RFC3339Nano))
	git = gitWithAuth(git, gitToken).
		WithDirectory("/src", source).
		WithWorkdir("/src").
		WithExec([]string{"git", "config", "--global", "--add", "safe.directory", "/src"}).
		WithExec([]string{"git", "config", "user.email", "ci-bot@basis.com.br"}).
		WithExec([]string{"git", "config", "user.name", "CI Bot"})

	// Stage each file
	for _, f := range files {
		git = git.WithExec([]string{"git", "add", f})
	}

	git = git.WithExec([]string{"git", "commit", "-m", message})
	git = git.WithExec(bumpPushArgs(remoteUrl, branch))

	_, err := git.Sync(ctx)
	if err != nil {
		return fmt.Errorf("commit-and-push failed: %w", err)
	}

	fmt.Printf("CommitAndPush: pushed %d file(s) to %s\n", len(files), branch)
	return nil
}

// TagAndPush cria uma tag anotada em commitSha e faz push para o remote.
// Idempotente: se a tag já existe no remote (verificado via git ls-remote),
// retorna sem erro sem sobrescrever. Não assume que a tag seja inexistente
// localmente — usa -f ao criar para cobrir o caso de tag herdada do clone.
// +cache="never"
func (u *OrchestratorUtils) TagAndPush(
	ctx context.Context,
	// Diretório raiz do repositório Git (deve conter o commit alvo no histórico).
	source *dagger.Directory,
	// Nome da tag (ex: "v1.2.3", "bl_org_2026.04.19.1").
	tagName string,
	// SHA completo do commit onde a tag será criada.
	commitSha string,
	// Mensagem da tag anotada (suporta múltiplas linhas).
	message string,
	// URL limpa do remote Git sem credenciais (ex: https://gitlab.com/org/repo.git).
	remoteUrl string,
	// Token de autenticação Git para ls-remote e push.
	// +optional
	gitToken *dagger.Secret,
) error {
	if tagName == "" {
		return fmt.Errorf("tagName é obrigatório")
	}
	if commitSha == "" {
		return fmt.Errorf("commitSha é obrigatório")
	}
	if err := validateCleanRemoteURL(remoteUrl); err != nil {
		return err
	}

	// Verificação idempotente no remote. CACHE_BUSTER garante que runs futuras
	// não reutilizem o resultado de um ls-remote antigo (Dagger cacheia execs).
	checkGit := dag.Container().From("alpine/git:v2.54.1").
		WithEnvVariable("GIT_SSL_CAINFO", "/etc/ssl/certs/ca-certificates.crt").
		WithEnvVariable("CACHE_BUSTER", time.Now().Format(time.RFC3339Nano))
	checkOutput, err := gitWithAuth(checkGit, gitToken).
		WithExec([]string{"git", "ls-remote", "--tags", remoteUrl, "refs/tags/" + tagName}).
		Stdout(ctx)
	if err != nil {
		return fmt.Errorf("git ls-remote falhou para %s: %w", tagName, err)
	}
	if strings.TrimSpace(checkOutput) != "" {
		fmt.Printf("TagAndPush: tag %s já existe no remote — skipping.\n", tagName)
		return nil
	}

	pushGit := dag.Container().From("alpine/git:v2.54.1").
		WithEnvVariable("GIT_SSL_CAINFO", "/etc/ssl/certs/ca-certificates.crt").
		WithEnvVariable("CACHE_BUSTER", time.Now().Format(time.RFC3339Nano))
	_, err = gitWithAuth(pushGit, gitToken).
		WithDirectory("/src", source).
		WithWorkdir("/src").
		WithExec([]string{"git", "config", "--global", "--add", "safe.directory", "/src"}).
		WithExec([]string{"git", "config", "user.email", "ci-bot@basis.com.br"}).
		WithExec([]string{"git", "config", "user.name", "CI Bot"}).
		WithExec([]string{"git", "tag", "-a", "-f", tagName, commitSha, "-m", message}).
		WithExec([]string{"git", "push", remoteUrl, "refs/tags/" + tagName}).
		Sync(ctx)
	if err != nil {
		return fmt.Errorf("tag-and-push %s falhou: %w", tagName, err)
	}

	fmt.Printf("TagAndPush: tag %s criada em %s e enviada ao remote.\n", tagName, commitSha)
	return nil
}

// revisionPlaceholder é o valor que um reactor Maven "CI-friendly" coloca em <version>: a versão
// real vive na property <revision>, resolvida em build time por -Drevision / flatten-maven-plugin.
const revisionPlaceholder = "${revision}"

// bumpPomVersion substitui a versão do projeto num pom.xml usando o XML decoder,
// preservando toda a formatação original do arquivo.
//
// Encontra a <version> filha direta de <project>. Se ela for o placeholder ${revision},
// substitui a property <revision> em vez do placeholder — reescrever o placeholder quebraria
// o reactor, que depende dele para propagar a versão aos módulos.
func bumpPomVersion(content, version string) (string, error) {
	oldVersion, startOff, endOff, found, err := findPomElement(content, "project", "version")
	if err != nil {
		return "", err
	}
	if !found {
		return "", fmt.Errorf("pom.xml: no project <version> found")
	}

	if strings.TrimSpace(oldVersion) != revisionPlaceholder {
		return replacePomElementAt(content, "version", oldVersion, version, startOff, endOff)
	}

	oldRevision, revStart, revEnd, found, err := findPomElement(content, "project", "properties", "revision")
	if err != nil {
		return "", err
	}
	if !found {
		return "", fmt.Errorf(
			"pom.xml: <version>%s</version> requires a <revision> property under <properties>",
			revisionPlaceholder)
	}
	return replacePomElementAt(content, "revision", oldRevision, version, revStart, revEnd)
}

// findPomElement devolve o conteúdo textual e o intervalo de bytes [start, end]
// do primeiro elemento cujo caminho completo corresponde a path (ex: project/properties/revision).
// Guardar os offsets do decoder XML garante que <project><version> nunca colida com <parent><version>.
func findPomElement(content string, path ...string) (string, int64, int64, bool, error) {
	decoder := xml.NewDecoder(strings.NewReader(content))
	var stack []string
	for {
		tokStart := decoder.InputOffset()
		tok, err := decoder.Token()
		if err != nil {
			// EOF ou XML malformado: para o efeito do bump, o elemento simplesmente não está lá.
			return "", 0, 0, false, nil
		}
		switch t := tok.(type) {
		case xml.StartElement:
			stack = append(stack, t.Name.Local)
			if slices.Equal(stack, path) {
				var value string
				if err := decoder.DecodeElement(&value, &t); err != nil {
					return "", 0, 0, false, fmt.Errorf("pom.xml: failed to decode <%s>: %w", t.Name.Local, err)
				}
				return value, tokStart, decoder.InputOffset(), true, nil
			}
		case xml.EndElement:
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
		}
	}
}

// replacePomElementAt troca <tag>oldValue</tag> estritamente dentro do trecho [start, end]
// localizado pelo parser XML, preservando indentação, comentários e <parent><version> intactos.
func replacePomElementAt(content, tag, oldValue, newValue string, start, end int64) (string, error) {
	if start < 0 || end > int64(len(content)) || start > end {
		return "", fmt.Errorf("pom.xml: invalid offset [%d:%d] for <%s>", start, end, tag)
	}
	segment := content[start:end]
	target := "<" + tag + ">" + oldValue + "</" + tag + ">"
	idx := strings.Index(segment, target)
	if idx < 0 {
		return "", fmt.Errorf("pom.xml: could not locate <%s>%s</%s> in source", tag, oldValue, tag)
	}
	absIdx := int(start) + idx
	replacement := "<" + tag + ">" + newValue + "</" + tag + ">"
	return content[:absIdx] + replacement + content[absIdx+len(target):], nil
}

// bumpPackageJsonVersion substitui a versão top-level num package.json usando encoding/json.
// Preserva a formatação original substituindo apenas o valor do campo "version" de nível 1.
func bumpPackageJsonVersion(content, version string) (string, error) {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal([]byte(content), &raw); err != nil {
		return "", fmt.Errorf("package.json: %w", err)
	}

	oldVersionRaw, ok := raw["version"]
	if !ok {
		return "", fmt.Errorf("package.json: no \"version\" field found")
	}

	var oldVersion string
	if err := json.Unmarshal(oldVersionRaw, &oldVersion); err != nil {
		return "", fmt.Errorf("package.json: invalid version value: %w", err)
	}

	// Localiza a chave "version" exclusivamente no objeto raiz (profundidade 1)
	// para não confundir com "scripts": { "version": "..." }.
	dec := json.NewDecoder(strings.NewReader(content))
	tok, err := dec.Token()
	if err != nil || tok != json.Delim('{') {
		return "", fmt.Errorf("package.json: expected root object")
	}
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return "", fmt.Errorf("package.json: %w", err)
		}
		key, _ := keyTok.(string)
		valStart := dec.InputOffset()
		var discard json.RawMessage
		if err := dec.Decode(&discard); err != nil {
			return "", fmt.Errorf("package.json: %w", err)
		}
		valEnd := dec.InputOffset()
		if key == "version" {
			segment := content[valStart:valEnd]
			oldQuoted := `"` + oldVersion + `"`
			idx := strings.Index(segment, oldQuoted)
			if idx < 0 {
				return "", fmt.Errorf("package.json: could not locate version value in source")
			}
			absIdx := int(valStart) + idx
			return content[:absIdx] + `"` + version + `"` + content[absIdx+len(oldQuoted):], nil
		}
	}
	return "", fmt.Errorf("package.json: could not locate top-level \"version\" key in source")
}

// pyProject representa a estrutura mínima de um pyproject.toml para extrair [project].version.
type pyProject struct {
	Project struct {
		Version string `toml:"version"`
	} `toml:"project"`
}

// bumpPyprojectVersion substitui [project].version num pyproject.toml usando go-toml.
// Preserva a formatação original (incluindo aspas simples ou duplas) ancorando na chave `version`.
func bumpPyprojectVersion(content, version string) (string, error) {
	var cfg pyProject
	if err := toml.Unmarshal([]byte(content), &cfg); err != nil {
		return "", fmt.Errorf("pyproject.toml: %w", err)
	}

	oldVersion := cfg.Project.Version
	if oldVersion == "" {
		return "", fmt.Errorf("pyproject.toml: no [project].version found")
	}

	projectIdx := strings.Index(content, "[project]")
	if projectIdx < 0 {
		return "", fmt.Errorf("pyproject.toml: [project] section not found")
	}

	afterProject := content[projectIdx:]
	// Limita a busca à seção [project] (antes da próxima seção [xxx]).
	sectionEnd := len(afterProject)
	if nextSec := regexp.MustCompile(`(?m)^\[`).FindStringIndex(afterProject[len("[project]"):]); nextSec != nil {
		sectionEnd = len("[project]") + nextSec[0]
	}
	section := afterProject[:sectionEnd]

	re := regexp.MustCompile(`(?m)^(\s*version\s*=\s*)(["'])` + regexp.QuoteMeta(oldVersion) + `(["'])`)
	loc := re.FindStringSubmatchIndex(section)
	if loc == nil {
		return "", fmt.Errorf("pyproject.toml: could not locate version value in [project] section")
	}
	// loc[4]:loc[5] é a aspa de abertura; loc[6]:loc[7] é a aspa de fechamento.
	openQuote := section[loc[4]:loc[5]]
	closeQuote := section[loc[6]:loc[7]]
	if openQuote != closeQuote {
		return "", fmt.Errorf("pyproject.toml: mismatched quotes around version value")
	}
	absStart := projectIdx + loc[4]
	absEnd := projectIdx + loc[7]
	return content[:absStart] + openQuote + version + closeQuote + content[absEnd:], nil
}

// bumpFileVersion substitui a versão no conteúdo do arquivo, baseado no tipo.
// O tipo "plain" escreve somente a versão e uma quebra de linha; o tipo vazio
// mantém a inferência histórica pelo nome do arquivo.
func bumpFileVersion(content, version, filename, versionType string) (string, error) {
	if versionType == "plain" {
		return version + "\n", nil
	}
	switch filename {
	case "pom.xml":
		return bumpPomVersion(content, version)
	case "package.json":
		return bumpPackageJsonVersion(content, version)
	case "pyproject.toml":
		return bumpPyprojectVersion(content, version)
	default:
		return "", fmt.Errorf("unsupported version file type: %s", filename)
	}
}

// BumpAndCommitVersions faz bump de versão nos arquivos especificados e commita+push.
//
// O bump é reaplicado sobre o head remoto da branch, não sobre o checkout da pipeline: busca
// `git fetch <remote> <branch>`, lê os arquivos de versão desse head e só grava quando a
// versão nova é maior que a do arquivo (CalVer comparado por partes numéricas; versão do
// arquivo não interpretável ⇒ grava). Nada a gravar ⇒ sem commit e sem erro. Se o push for
// recusado por corrida (a branch andou ou o ref foi travado), repete desde o fetch, até
// maxBumpAttempts. Qualquer outra falha de push falha a chamada.
//
// CommitAndPush, usado direto por outros consumidores, não ganha esse laço: ele commita o
// conteúdo que o chamador já calculou sobre o source recebido, sem saber reaplicá-lo.
// VersionFileTypes deve ficar alinhado a VersionFiles. Um tipo vazio mantém a
// inferência histórica pelo nome (pom.xml, package.json, pyproject.toml);
// "plain" substitui o conteúdo inteiro pela versão.
// +cache="never"
func (u *OrchestratorUtils) BumpAndCommitVersions(
	ctx context.Context,
	// Diretório raiz do repositório Git.
	source *dagger.Directory,
	// Arquivos de versão a bumpar (ex: ["admin_backend/pom.xml", "frontend/package.json"]).
	versionFiles []string,
	// Formatos dos arquivos, alinhados a versionFiles.
	versionFileTypes []string,
	// Nova versão a aplicar.
	version string,
	// Mensagem do commit.
	message string,
	// Branch de destino para o push.
	branch string,
	// URL limpa do remote Git sem credenciais (ex: https://gitlab.com/org/repo.git).
	remoteUrl string,
	// Token de autenticação Git para fetch e push.
	// +optional
	gitToken *dagger.Secret,
) error {
	if len(versionFiles) == 0 {
		return nil
	}
	if len(versionFileTypes) != len(versionFiles) {
		return fmt.Errorf("version file types must match version files: got %d types for %d files", len(versionFileTypes), len(versionFiles))
	}
	if err := validateCleanRemoteURL(remoteUrl); err != nil {
		return err
	}

	return runBump(ctx, newDaggerBumpFetcher(source, branch, remoteUrl, gitToken),
		versionFiles, versionFileTypes, version, message, maxBumpAttempts)
}

// GitLabConfig stores the data needed to report commit statuses to GitLab.
type GitLabConfig struct {
	Host        string         // URL base (ex: "https://gitlab.com")
	TokenSecret *dagger.Secret // Token com scope `api`
	ProjectID   string         // ID numérico ou path URL-encoded
}

// NewGitLabConfig validates the provided inputs and returns a GitLab configuration for commit statuses.
func (u *OrchestratorUtils) NewGitLabConfig(
	// URL base do GitLab (ex: "https://gitlab.com").
	host string,
	// Token com scope `api` para autenticação.
	tokenSecret *dagger.Secret,
	// ID numérico ou path URL-encoded do projeto.
	projectID string,
) (*GitLabConfig, error) {
	if host == "" {
		return nil, fmt.Errorf("host is empty")
	}
	if tokenSecret == nil {
		return nil, fmt.Errorf("token secret is empty")
	}
	if projectID == "" {
		return nil, fmt.Errorf("project ID is empty")
	}
	return &GitLabConfig{
		Host:        host,
		TokenSecret: tokenSecret,
		ProjectID:   projectID,
	}, nil
}

// Promote promove imagens de um registry de staging para production,
// relendo a versão original do label OCI e fazendo crane copy com tag production-{version}.
//
// projectImagesJson mapeia "caminho_imagem_no_registry" -> "path_no_repo".
//
// Devolve as refs de destino que foram efetivamente copiadas, uma por linha. As imagens que já
// estavam em produção ficam de fora: quem chama usa essa lista para relatar o que entrou nesta
// promoção, e o total de imagens do projeto ele já conhece pela própria configuração.
// +cache="never"
func (u *OrchestratorUtils) Promote(
	ctx context.Context,
	// Diretório raiz do repositório Git.
	source *dagger.Directory,
	// JSON {"imagem_no_registry":"repo_path"}
	projectImagesJson string,
	// Registry de origem (staging).
	srcRegistry string,
	// Usuário para autenticação nos registries.
	registryUser string,
	// Senha para autenticação nos registries.
	registryPass *dagger.Secret,
	// Registry de destino (production). Se vazio, usa srcRegistry.
	// +optional
	dstRegistry string,
	// Ref Git da branch onde as imagens foram construídas (ex: "origin/develop").
	// Se vazio, busca a partir de HEAD.
	// +optional
	buildBranch string,
) (string, error) {
	if dstRegistry == "" {
		dstRegistry = srcRegistry
	}

	projectImages, err := parseProjectImages(projectImagesJson)
	if err != nil {
		return "", err
	}

	crane := dag.Container().From("gcr.io/go-containerregistry/crane:debug").
		// Sem o cache buster o Dagger reaproveita o resultado de um `crane digest`
		// anterior, e a comparação de digests abaixo decidiria com base no estado
		// do registry de outra execução. Mesmo motivo do TagAndPush.
		WithEnvVariable("CACHE_BUSTER", time.Now().Format(time.RFC3339Nano))
	crane = craneLogin(crane, srcRegistry, registryUser, registryPass)

	if dstRegistry != srcRegistry {
		crane = craneLogin(crane, dstRegistry, registryUser, registryPass)
	}

	var promoted strings.Builder
	for _, imagePath := range sortedKeys(projectImages) {
		repoPaths := projectImages[imagePath]
		lastSha, err := u.GetLastCommitSha(ctx, source, repoPaths, buildBranch)
		if err != nil {
			return "", fmt.Errorf("failed to get last commit SHA for %v: %w", repoPaths, err)
		}
		if lastSha == "" {
			return "", fmt.Errorf("nenhum commit encontrado para %v em %q — verifique se o target já foi commitado na branch ou se GIT_DEPTH é suficiente", repoPaths, buildBranch)
		}

		srcImageRef := fmt.Sprintf("%s/%s:sha-%s", srcRegistry, imagePath, lastSha)

		fmt.Printf("🔍 Inspecionando imagem: %s\n", srcImageRef)

		// Lê label de versão da imagem.
		//
		// Um erro aqui é fatal de propósito. Antes a promoção seguia em frente, e o
		// job terminava verde sem ter promovido nada: uma imagem faltante ficava
		// indistinguível de uma promoção bem-sucedida, e o serviço permanecia em
		// produção na versão anterior sem nenhum sinal.
		//
		// O `From` é o engine resolvendo a imagem, não o crane: o `crane auth login`
		// acima não vale para ele. Sem a credencial explícita o engine recorre ao que
		// tiver à mão (cache de uma resolução anterior, login do host), e a mesma
		// imagem que resolveu de manhã falhou à tarde com `no basic auth credentials`.
		originalVersion, err := dag.Container().
			WithRegistryAuth(srcRegistry, registryUser, registryPass).
			From(srcImageRef).
			Label(ctx, "org.opencontainers.image.version")
		if err != nil {
			return "", fmt.Errorf("falha ao ler o label de versão de %s: %w — a imagem existe? verifique a pipeline de develop", srcImageRef, err)
		}
		if originalVersion == "" {
			return "", fmt.Errorf("%s não tem o label org.opencontainers.image.version — a imagem não foi construída pelo pipeline padrão", srcImageRef)
		}

		dstImageRef := fmt.Sprintf("%s/%s:production-%s", dstRegistry, imagePath, originalVersion)

		// Só os serviços alterados desde a última promoção têm o que copiar. Os
		// demais continuam apontando para a mesma imagem que já foi promovida, e
		// recopiá-los reescreve uma tag idêntica: gasta tráfego de registry e
		// afoga, no log, quais serviços de fato entraram nesta promoção.
		srcDigest := imageDigest(ctx, crane, srcImageRef)
		if srcDigest != "" && srcDigest == imageDigest(ctx, crane, dstImageRef) {
			fmt.Printf("⏭️  Já promovida: %s\n", dstImageRef)
			continue
		}

		fmt.Printf("📦 Promovendo: %s -> %s\n", srcImageRef, dstImageRef)

		_, err = crane.WithExec([]string{"crane", "copy", srcImageRef, dstImageRef}).Sync(ctx)
		if err != nil {
			return "", fmt.Errorf("falha na promoção de %s: %w", imagePath, err)
		}

		promoted.WriteString(dstImageRef + "\n")
	}
	return promoted.String(), nil
}

// imageDigest devolve o digest da tag, ou "" quando ela não existe ou não pôde
// ser consultada.
//
// O erro é engolido de propósito: a tag de destino não existir é o caso normal
// da primeira promoção de um serviço, e `crane digest` não distingue isso de uma
// falha de rede ou de credencial. Tratar todo erro como "não sei" faz a promoção
// seguir para o copy — que é exatamente o comportamento anterior a esta
// verificação, e onde um erro real volta a aparecer com a mensagem certa.
func imageDigest(ctx context.Context, crane *dagger.Container, ref string) string {
	digest, err := crane.WithExec([]string{"crane", "digest", ref}).Stdout(ctx)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(digest)
}
