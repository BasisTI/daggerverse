package main

import (
	"context"
	"dagger/orchestrator/internal/dagger"
	"fmt"
	"sort"
	"strings"

	"github.com/BasisTI/daggerverse/pipeline"
	"github.com/BasisTI/daggerverse/pipeline/config"
	"github.com/BasisTI/daggerverse/pipeline/imageref"
)

// qualityModulePath informa à estratégia onde o target vive dentro da raiz do
// repositório, que é o que o check de qualidade monta.
//
// No modo reactor o próprio `module` já é o path dentro do reactor e a montagem
// da raiz é implícita, então não há nada a informar.
func qualityModulePath(rt config.ResolvedTarget, sourcePath string) string {
	if rt.Reactor {
		return ""
	}
	return moduleSubpath(sourcePath)
}

// moduleSubpath normaliza o path do target para uso como subdiretório do mount:
// a raiz do repositório vira string vazia, que é como maven e npm expressam
// "o projeto é a própria árvore montada".
func moduleSubpath(sourcePath string) string {
	if sourcePath == pipeline.RepoRoot {
		return ""
	}
	return sourcePath
}

// pullRequestOptions monta os `-Dsonar.pullrequest.*` que transformam a análise de uma branch
// qualquer em análise de Pull Request.
//
// É o que faz o SonarQube (a) calcular código novo pelo diff contra a base, em vez do período de
// new code do projeto, e (b) ter um objeto PR onde pendurar o comentário na MR. Sem esses três
// parâmetros a análise de uma MR aterrissa na branch principal do projeto e não há o que decorar --
// o binding com o GitLab e o "monorepository support" são pré-requisitos, não gatilhos.
//
// Devolve nil se qualquer um dos três faltar: uma análise de PR pela metade é rejeitada pelo
// scanner, e cair de volta na análise de branch é o comportamento correto fora de MR.
func pullRequestOptions(key, branch, base string) []string {
	if key == "" || branch == "" || base == "" {
		return nil
	}
	return []string{
		"-Dsonar.pullrequest.key=" + key,
		"-Dsonar.pullrequest.branch=" + branch,
		"-Dsonar.pullrequest.base=" + base,
	}
}

// branchOptions monta o `-Dsonar.branch.name` que diz ao servidor em qual branch do projeto a
// análise deve ser gravada.
//
// Sem ele o scanner grava na branch principal do projeto, seja qual for a branch do git que está
// sendo analisada. Uma varredura de `develop` sem esse parâmetro aterrissa na `main` do SonarQube:
// código de integração registrado como produção, sem erro nenhum no log -- é o modo de falha que
// esta opção existe para impedir.
//
// Mutuamente exclusivo com pullRequestOptions: quem decide entre os dois é CheckQuality, que
// recusa a combinação em vez de escolher um por precedência.
func branchOptions(branch string) []string {
	if branch == "" {
		return nil
	}
	return []string{"-Dsonar.branch.name=" + branch}
}

// buildStrategy escolhe a estratégia de publish do target. As estratégias fecham
// sobre o ResolvedTarget: a lib pipeline não carrega mais nenhum campo de
// configuração opaco.
func buildStrategy(rt config.ResolvedTarget, group string, nvdApiKey *dagger.Secret, collect *reportCollector) (pipeline.BuildStrategy[*dagger.Directory, *dagger.Secret], error) {
	switch rt.Type {
	case config.TypeMaven:
		return publishMaven(rt, group, nvdApiKey, collect), nil
	case config.TypeNpm:
		return publishNpm(rt, group), nil
	case config.TypeUv:
		return publishUv(rt, group), nil
	case config.TypeDockerfile:
		return publishDockerfile(rt, group), nil
	default:
		return nil, fmt.Errorf("target %q: type %q não tem estratégia de build", rt.Name, rt.Type)
	}
}

// qualityStrategy escolhe o check de qualidade do target.
//
// O despacho é pelo tipo EFETIVO DE QUALITY, não pelo tipo de build: um target
// cuja imagem sai de um Dockerfile próprio mas cujo código é um projeto Python
// declara `quality-type = "uv"` e roda checkUv normalmente. Sem `quality-type`,
// QualityType é igual a Type e o despacho é o de sempre.
func qualityStrategy(rt config.ResolvedTarget, sonarExtra []string, nvdApiKey *dagger.Secret, registry registryCredential) (pipeline.QualityStrategy[*dagger.Directory, *dagger.Secret], error) {
	switch rt.QualityType {
	case config.TypeMaven:
		return checkMaven(rt, sonarExtra, nvdApiKey, registry), nil
	case config.TypeNpm:
		return checkNpm(rt, sonarExtra, registry), nil
	case config.TypeUv:
		return checkUv(rt, sonarExtra), nil
	default:
		return nil, fmt.Errorf(
			"target %q: sonar = true não é suportado em targets type = %q sem quality-type "+
				"(não há build system para rodar testes e análise estática); "+
				"declare quality-type = \"maven\" | \"npm\" | \"uv\"", rt.Name, rt.Type)
	}
}

// --- maven ---

// mavenModule é o módulo passado ao FullBuild: no modo reactor é o path do
// módulo dentro do reactor; fora dele, o próprio nome do target.
func mavenModule(rt config.ResolvedTarget, target string) string {
	if rt.Reactor {
		return rt.Module
	}
	return target
}

// mavenOpts monta as opções do módulo maven. A chave do NVD e a credencial do registro não vêm do
// TOML: são segredo, e o TOML é versionado. Chegam pela invocação, como o token do Sonar.
//
// A credencial só serve ao Testcontainers de um target com use-docker, e o módulo a ignora nos
// demais. Quem não roda testes (análise sobre relatórios, inventário) passa registryCredential{}.
func mavenOpts(rt config.ResolvedTarget, nvdApiKey *dagger.Secret, registry registryCredential) dagger.MavenOpts {
	return dagger.MavenOpts{
		RegistryHost:       registry.host,
		RegistryUser:       registry.user,
		RegistryPassword:   registry.password,
		BuildImage:         rt.MavenImage,
		UseDocker:          rt.UseDocker,
		ReactorMode:        rt.Reactor,
		ExtraOptions:       rt.ExtraOptions,
		SonarPluginVersion: rt.SonarPluginVersion,
		NvdAPIKey:          nvdApiKey,
		Customizations:     rt.Customizations,
	}
}

// mavenSource remove os diretórios target/ antes de subir a árvore ao engine,
// como faziam os orchestrators por projeto.
func mavenSource(source *dagger.Directory) *dagger.Directory {
	return dag.Directory().WithDirectory("/", source, dagger.DirectoryWithDirectoryOpts{
		Exclude: []string{"target/", "**/target/", reportsExcludeDir},
	})
}

// publishMaven publica a imagem do target. Com collect, guarda também o que a análise do Sonar
// reaproveita do target/ do build; sem ele (publish-all) o comportamento é o de sempre.
func publishMaven(rt config.ResolvedTarget, group string, nvdApiKey *dagger.Secret, collect *reportCollector) pipeline.BuildStrategy[*dagger.Directory, *dagger.Secret] {
	return func(
		ctx context.Context, source *dagger.Directory,
		module, commitSha, version, registry, registryUser string,
		registryPassword *dagger.Secret,
	) (string, error) {
		// A credencial que publica a imagem autentica também o pull das imagens de teste.
		m := dag.Maven(mavenOpts(rt, nvdApiKey, registryCredential{host: registry, user: registryUser, password: registryPassword}))
		// Fase 1 da publicação em duas fases: o Jib publica exclusivamente a tag :sha-<commit>
		// (invisível para o ArgoCD Image Updater), mantendo a versão CalVer real nos labels OCI
		// e no pom.xml. As tags CalVer são aplicadas em bloco paralelo na Fase 2 após todos os builds.
		dockerConfig := m.NewDockerBuildConfig(imageref.Ref(registry, group, rt.Image, "sha-"+commitSha), "", registryUser, registryPassword)
		result := m.FullBuild(mavenSource(source), mavenModule(rt, module), commitSha, version,
			dagger.MavenFullBuildOpts{DockerConfig: dockerConfig})
		image, err := result.ImageURL(ctx)
		if err != nil {
			return "", err
		}
		if collect != nil && collectsReports(rt) {
			// Falha ao inventariar não derruba o publish: o target só não é reaproveitado, e a
			// análise roda o check completo dele.
			inputs, stampErr := stampInputs(ctx, m.AnalysisInputs(result.Tree()), rt.Name, commitSha)
			if stampErr != nil {
				fmt.Printf("⚠️  Relatórios de %s não exportados para a análise: %v\n", rt.Name, stampErr)
			} else {
				collect.add(rt.Name, inputs)
			}
		}
		return image, nil
	}
}

func checkMaven(rt config.ResolvedTarget, sonarExtra []string, nvdApiKey *dagger.Secret, registry registryCredential) pipeline.QualityStrategy[*dagger.Directory, *dagger.Secret] {
	return func(
		ctx context.Context, source *dagger.Directory,
		module, sourcePath, sonarHost string, sonarToken *dagger.Secret,
	) error {
		m := dag.Maven(mavenOpts(rt, nvdApiKey, registry))
		// A chave do Sonar vem do target resolvido, não do argumento `module`:
		// aqui `module` é o path do módulo no reactor, e a chave é o
		// identificador do projeto no servidor (default: o nome do target).
		sonarConfig := m.NewSonarConfig(sonarHost, sonarToken, true, sonarExtra,
			dagger.MavenNewSonarConfigOpts{ProjectKey: rt.SonarProjectKey})
		// Versão vazia: o check não publica nada e não reescreve o pom. A versão
		// declarada nele -- a última publicada -- é a que o Sonar registra.
		result := m.FullBuild(mavenSource(source), mavenModule(rt, module), "", "",
			dagger.MavenFullBuildOpts{
				SonarConfig: sonarConfig,
				ModulePath:  qualityModulePath(rt, sourcePath),
			})
		_, err := result.ImageURL(ctx)
		return err
	}
}

// checkMavenFromReports analisa o target sobre o target/ que o publish deixou, sem `verify` nem testes.
//
// A configuração do Sonar é a de checkMaven; muda só quem prepara o target/.
func checkMavenFromReports(rt config.ResolvedTarget, sonarExtra []string, nvdApiKey *dagger.Secret, reports *dagger.Directory) pipeline.QualityStrategy[*dagger.Directory, *dagger.Secret] {
	return func(
		ctx context.Context, source *dagger.Directory,
		module, sourcePath, sonarHost string, sonarToken *dagger.Secret,
	) error {
		m := dag.Maven(mavenOpts(rt, nvdApiKey, registryCredential{}))
		sonarConfig := m.NewSonarConfig(sonarHost, sonarToken, true, sonarExtra,
			dagger.MavenNewSonarConfigOpts{ProjectKey: rt.SonarProjectKey})
		result := m.AnalyzeFromReports(mavenSource(source), mavenModule(rt, module), reports, sonarConfig,
			dagger.MavenAnalyzeFromReportsOpts{ModulePath: qualityModulePath(rt, sourcePath)})
		_, err := result.ImageURL(ctx)
		return err
	}
}

// --- security ---

// SecurityProfile é o perfil Maven que liga as verificações de segurança do projeto.
//
// O nome é do contrato entre o CI e o pom, não de uma ferramenta: hoje o perfil carrega
// só o OWASP Dependency-Check, e é para dentro dele que vão as próximas verificações.
// Projeto que não declara o perfil não quebra -- o Maven avisa que o perfil não existe e
// segue com o `verify` normal.
const SecurityProfile = "security-check"

// SecurityReportFormats são os formatos pedidos ao Dependency-Check: HTML para gente ler no
// artefato do job, JSON para máquina e JUNIT para a aba Tests da pipeline do GitLab, que no CE
// é o único lugar da interface onde o resultado aparece sem MR (a varredura nasce de
// agendamento). O JUnit traz uma dependência por suíte e cada vulnerabilidade como falha; com
// junitFailOnCVSS no default (0), qualquer CVE conta.
//
// Vai por -Dformats porque o plugin (13.x) liga o parâmetro `formats` à property de mesmo
// nome, e `formats`, quando preenchido, prevalece sobre `format` -- que é o que os poms
// costumam declarar, ou nem declarar (default HTML). O limite: configuração explícita no pom
// vence property de linha de comando, então um pom que declare `<formats>` fica com os
// formatos dele e o -D é ignorado. Nesse caso o artefato traz só o que o pom pede.
const SecurityReportFormats = "HTML,JSON,JUNIT"

// securityScan roda a varredura de um target e devolve os relatórios e o código de saída do mvn.
type securityScan func(ctx context.Context, source *dagger.Directory) (*dagger.Directory, int, error)

// securityMaven roda o `verify` do target com o perfil de segurança ligado e sem Sonar.
//
// Sem Sonar a varredura para em `mvn clean verify`, que é o que ela quer. O gate do Sonar já
// roda na merge request e na develop; repeti-lo aqui faria o agendamento falhar por dívida
// antiga que ninguém acabou de introduzir, e o vermelho de um scan de segurança precisa
// significar uma coisa só.
//
// Usa SecurityScan, e não FullBuild, porque FullBuild descarta o container quando o mvn falha
// -- e com ele o relatório, que é o que o build vermelho tem de mais útil.
//
// securityData, quando não nulo, é a base NVD pronta: o módulo maven a monta e desliga o
// autoUpdate do plugin. Nulo, o plugin atualiza a base sozinho (o modo sem credencial).
//
// A credencial do registro vai ao Testcontainers do `verify` (target com use-docker), como no check
// completo; sem ela o módulo maven não monta nada.
//
// ExtraOptions é reconstruída em vez de ter o perfil anexado: rt.ExtraOptions vem do
// pipeline.toml e é compartilhada por todos os targets resolvidos da mesma config, então
// um append nela vazaria o -P para os outros builds.
func securityMaven(rt config.ResolvedTarget, nvdApiKey *dagger.Secret, registry registryCredential, securityData *dagger.Directory) securityScan {
	return func(ctx context.Context, source *dagger.Directory) (*dagger.Directory, int, error) {
		opts := mavenOpts(rt, nvdApiKey, registry)
		opts.ExtraOptions = append(append([]string{}, rt.ExtraOptions...),
			"-P"+SecurityProfile, "-Dformats="+SecurityReportFormats)
		qt := qualityTarget{Path: rt.Path, MountPath: rt.SourcePath}
		result := dag.Maven(opts).SecurityScan(mavenSource(source), mavenModule(rt, rt.Name),
			dagger.MavenSecurityScanOpts{ModulePath: qualityModulePath(rt, qt.EffectiveMountPath(rt.Name)), SecurityData: securityData})
		exitCode, err := result.ExitCode(ctx)
		if err != nil {
			return nil, 0, err
		}
		return result.Reports(), exitCode, nil
	}
}

// --- npm ---

// DefaultRegistryHost é o registro das imagens da Basis. Vale quando check-quality e
// check-quality-from-reports não recebem --registry: o template do CI só lhes passa o usuário e a
// senha, e o host da credencial dos testes Maven precisa vir de algum lugar. O publish-all sempre
// recebe o host de verdade, e --registry nos dois checks o sobrescreve.
const DefaultRegistryHost = "basis-registry.basis.com.br"

// registryHostOrDefault devolve o host informado, ou DefaultRegistryHost se vier vazio.
func registryHostOrDefault(host string) string {
	if strings.TrimSpace(host) == "" {
		return DefaultRegistryHost
	}
	return host
}

// registryCredential é o host, o usuário e a senha do registro, os mesmos do publish das imagens
// (EXTERNAL_REGISTRY_URL/USER/PASSWORD no template). Os targets npm os usam no registro do .npmrc
// do projeto -- o Nexus da Basis, que não aceita mais leitura anônima --, e os maven com use-docker
// os entregam ao Testcontainers, só para o host.
//
// O host é do registro das imagens; o do npm vem do .npmrc e o npm ignora este campo.
type registryCredential struct {
	host     string
	user     string
	password *dagger.Secret
}

// npmOpts monta as opções do módulo npm. A credencial do registro não vem do TOML: é segredo, e o
// TOML é versionado. Chega pela invocação, como a do registry das imagens.
func npmOpts(rt config.ResolvedTarget, registry registryCredential) dagger.NpmOpts {
	return dagger.NpmOpts{
		BuildImage:       rt.NpmBuildImage,
		RunImage:         rt.NpmRunImage,
		RegistryUser:     registry.user,
		RegistryPassword: registry.password,
	}
}

func publishNpm(rt config.ResolvedTarget, group string) pipeline.BuildStrategy[*dagger.Directory, *dagger.Secret] {
	return func(
		ctx context.Context, source *dagger.Directory,
		module, commitSha, version, registry, registryUser string,
		registryPassword *dagger.Secret,
	) (string, error) {
		// A mesma credencial que publica a imagem autentica o `npm ci` no registro do .npmrc.
		n := dag.Npm(source, npmOpts(rt, registryCredential{user: registryUser, password: registryPassword}))
		dockerConfig := n.NewDockerBuildConfig(registry, group, rt.Image, registryUser, registryPassword)
		result := n.FullBuild(dagger.NpmFullBuildOpts{
			CommitSHA:    commitSha,
			Version:      version,
			ImageTag:     "sha-" + commitSha,
			DockerConfig: dockerConfig,
		})
		return result.ImageURL(ctx)
	}
}

func checkNpm(rt config.ResolvedTarget, sonarExtra []string, registry registryCredential) pipeline.QualityStrategy[*dagger.Directory, *dagger.Secret] {
	return func(
		ctx context.Context, source *dagger.Directory,
		module, sourcePath, sonarHost string, sonarToken *dagger.Secret,
	) error {
		opts := npmOpts(rt, registry)
		opts.ModulePath = moduleSubpath(sourcePath)
		n := dag.Npm(source, opts)
		sonarConfig := n.NewSonarConfig(sonarHost, sonarToken, rt.SonarProjectKey,
			dagger.NpmNewSonarConfigOpts{ExtraOptions: sonarExtra})
		result := n.FullBuild(dagger.NpmFullBuildOpts{SonarConfig: sonarConfig})
		_, err := result.ImageURL(ctx)
		return err
	}
}

// --- uv ---

func uvOpts(rt config.ResolvedTarget) dagger.UvOpts {
	return dagger.UvOpts{
		BuildImage:     rt.UvBuildImage,
		RunImage:       rt.UvRunImage,
		RunSubdir:      rt.RunSubdir,
		Customizations: rt.Customizations,
	}
}

func publishUv(rt config.ResolvedTarget, group string) pipeline.BuildStrategy[*dagger.Directory, *dagger.Secret] {
	return func(
		ctx context.Context, source *dagger.Directory,
		module, commitSha, version, registry, registryUser string,
		registryPassword *dagger.Secret,
	) (string, error) {
		u := dag.Uv(source, uvOpts(rt))
		dockerConfig := u.NewDockerBuildConfig(registry, group, rt.Image, registryUser, registryPassword)
		result := u.FullBuild(dagger.UvFullBuildOpts{
			CommitSHA:    commitSha,
			Version:      version,
			ImageTag:     "sha-" + commitSha,
			DockerConfig: dockerConfig,
		})
		return result.ImageURL(ctx)
	}
}

func checkUv(rt config.ResolvedTarget, sonarExtra []string) pipeline.QualityStrategy[*dagger.Directory, *dagger.Secret] {
	return func(
		ctx context.Context, source *dagger.Directory,
		module, sourcePath, sonarHost string, sonarToken *dagger.Secret,
	) error {
		// A árvore inteira é montada, e o módulo uv recorta o target pelo ModulePath.
		// Recortar aqui, como se fazia antes, deixava o .git para trás -- e sem SCM o
		// Sonar não sabe o que a MR mudou, marca o projeto todo como código novo e
		// reprova a merge request pelo débito histórico do target.
		opts := uvOpts(rt)
		opts.ModulePath = moduleSubpath(sourcePath)
		u := dag.Uv(source, opts)
		sonarConfig := u.NewSonarConfig(sonarHost, sonarToken, rt.SonarProjectKey,
			dagger.UvNewSonarConfigOpts{ExtraOptions: sonarExtra})
		result := u.FullBuild(dagger.UvFullBuildOpts{SonarConfig: sonarConfig})
		_, err := result.ImageURL(ctx)
		return err
	}
}

// --- dockerfile ---

// publishDockerfile builda o Dockerfile do target e publica a imagem.
//
// O Dockerfile é sempre relativo ao diretório montado: quando source-path é ".",
// o campo dockerfile precisa trazer o caminho completo a partir da raiz do repo
// (ex: "apps/judge-api/Dockerfile"), que é como o kaizenstat builda tudo.
func publishDockerfile(rt config.ResolvedTarget, group string) pipeline.BuildStrategy[*dagger.Directory, *dagger.Secret] {
	return func(
		ctx context.Context, source *dagger.Directory,
		module, commitSha, version, registry, registryUser string,
		registryPassword *dagger.Secret,
	) (string, error) {
		ref := imageref.Ref(registry, group, rt.Image, "sha-"+commitSha)

		container := source.DockerBuild(dagger.DirectoryDockerBuildOpts{Dockerfile: rt.Dockerfile})
		for _, label := range ociLabels(commitSha, version) {
			container = container.WithLabel(label.key, label.value)
		}
		if registryPassword != nil {
			container = container.WithRegistryAuth(registry, registryUser, registryPassword)
		}

		addr, err := container.Publish(ctx, ref)
		if err != nil {
			return "", fmt.Errorf("falha ao publicar %s: %w", module, err)
		}
		return addr, nil
	}
}

type ociLabel struct{ key, value string }

// ociLabels ordena os labels OCI para que a imagem resultante seja determinística.
func ociLabels(commitSha, version string) []ociLabel {
	raw := imageref.OCILabels(commitSha, version)
	keys := make([]string, 0, len(raw))
	for key := range raw {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	labels := make([]ociLabel, 0, len(keys))
	for _, key := range keys {
		labels = append(labels, ociLabel{key: key, value: raw[key]})
	}
	return labels
}
