package pipeline

import (
	"context"

	"github.com/BasisTI/daggerverse/gitlabci"
)

// DaggerOps encapsula as operações que dependem do Dagger SDK gerado.
// Cada orchestrator implementa estas callbacks com seu próprio internal/dagger.
type DaggerOps[Dir any, Secret any] struct {
	// GetChangedProjects retorna os nomes dos projetos alterados.
	GetChangedProjects func(ctx context.Context, source Dir, baseBranch, pathsJson string) ([]string, error)
	// GetSubDirectory retorna um subdiretório do source.
	GetSubDirectory func(source Dir, path string) Dir
	// TagWithVersion aplica a tag de versão (CalVer) em bloco sobre todas as imagens
	// publicadas na Fase 1 (com tag sha-{commitSha}) e devolve a lista final de imagens
	// com a tag de versão (uma por linha).
	TagWithVersion func(ctx context.Context, shaImages, version, registryUser string, registryPassword Secret) (string, error)
	// GitLabClient, quando não-nil, é usado para reportar commit statuses ao GitLab.
	GitLabClient *gitlabci.Client
}
