package main

import (
	"dagger/orchestrator-utils/internal/dagger"
	"fmt"
	"net/url"
	"strings"
)

const gitAskPassScript = `#!/bin/sh
case "$1" in
  *Username*) printf '%s\n' "${GIT_USERNAME:-oauth2}" ;;
  *) printf '%s\n' "$GIT_TOKEN" ;;
esac
`

// validateCleanRemoteURL garante que remoteUrl não traz credenciais embutidas
// (ex: https://oauth2:TOKEN@host/repo.git). O token deve entrar separado via
// *dagger.Secret para ser mascarado pelo engine em traces e ExecError.
func validateCleanRemoteURL(remoteUrl string) error {
	trimmed := strings.TrimSpace(remoteUrl)
	if trimmed == "" {
		return fmt.Errorf("remoteUrl é obrigatório")
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return fmt.Errorf("remoteUrl inválida: %w", err)
	}
	if u.User != nil {
		return fmt.Errorf("remoteUrl não pode conter credenciais embutidas; passe o token separadamente via gitToken")
	}
	return nil
}

// gitWithAuth configura GIT_ASKPASS com o token em variável secreta quando
// gitToken é fornecido, sem nunca colocar o segredo nos argumentos do git.
func gitWithAuth(git *dagger.Container, gitToken *dagger.Secret) *dagger.Container {
	if gitToken == nil {
		return git
	}
	return git.
		WithNewFile("/usr/local/bin/git-askpass.sh", gitAskPassScript, dagger.ContainerWithNewFileOpts{Permissions: 0o700}).
		WithSecretVariable("GIT_TOKEN", gitToken).
		WithEnvVariable("GIT_ASKPASS", "/usr/local/bin/git-askpass.sh").
		WithEnvVariable("GIT_TERMINAL_PROMPT", "0")
}

// craneLogin executa `crane auth login` passando registry e usuário como
// argumentos posicionais (nunca interpolados no shell) e a senha via Secret.
func craneLogin(crane *dagger.Container, registry, registryUser string, registryPass *dagger.Secret) *dagger.Container {
	return crane.
		WithSecretVariable("REGISTRY_PASS", registryPass).
		WithExec([]string{
			"sh", "-c",
			`crane auth login "$1" -u "$2" -p "$REGISTRY_PASS"`,
			"_", registry, registryUser,
		})
}
