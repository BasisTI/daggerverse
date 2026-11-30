package main

import (
	"dagger/orchestrator-utils/internal/dagger"
	"fmt"
	"net/url"
	"strings"
)

const gitCredentialHelperScript = `#!/bin/sh
if [ "$1" = "get" ]; then
  printf 'username=%s\npassword=%s\n' "${GIT_USERNAME:-oauth2}" "$GIT_TOKEN"
fi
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

// gitWithAuth configura um credential.helper que devolve o token a partir da
// variável secreta GIT_TOKEN quando gitToken é fornecido, sem nunca colocar o
// segredo nos argumentos do git nem depender de TTY/DISPLAY (como GIT_ASKPASS).
func gitWithAuth(git *dagger.Container, gitToken *dagger.Secret) *dagger.Container {
	if gitToken == nil {
		return git
	}
	return git.
		WithNewFile("/usr/local/bin/git-credential-env.sh", gitCredentialHelperScript, dagger.ContainerWithNewFileOpts{Permissions: 0o755}).
		WithSecretVariable("GIT_TOKEN", gitToken).
		WithEnvVariable("GIT_TERMINAL_PROMPT", "0").
		WithExec([]string{"git", "config", "--global", "credential.helper", "/usr/local/bin/git-credential-env.sh"})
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
