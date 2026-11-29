// Package sonarargs centraliza a montagem das opções de linha de comando de
// análise Sonar, compartilhada pelos módulos maven, npm e uv.
package sonarargs

import (
	"fmt"
	"strings"
)

// BuildOptions monta as opções `-Dsonar.*` da análise, na ordem canônica:
// host.url, token (quando informado), projectKey, qualitygate.wait e por fim as opções extras.
//
// Espaços e quebras de linha laterais (ex.: variáveis tipo File no GitLab CI) são
// removidos antes de montar os argumentos. Quando token é vazio, `-Dsonar.token` é
// omitido para permitir que os módulos entreguem o segredo exclusivamente via
// variável de ambiente `SONAR_TOKEN` (`WithSecretVariable`), evitando exposição em
// `/proc/<pid>/cmdline`, traces e mensagens de `ExecError`.
func BuildOptions(host, token, projectKey string, waitForQualityGate bool, extra []string) []string {
	var options []string

	if h := strings.TrimSpace(host); h != "" {
		options = append(options, fmt.Sprintf("-Dsonar.host.url=%s", h))
	}

	if t := strings.TrimSpace(token); t != "" {
		options = append(options, fmt.Sprintf("-Dsonar.token=%s", t))
	}

	if pk := strings.TrimSpace(projectKey); pk != "" {
		options = append(options, fmt.Sprintf("-Dsonar.projectKey=%s", pk))
	}

	if waitForQualityGate {
		options = append(options, "-Dsonar.qualitygate.wait=true")
	}

	options = append(options, extra...)

	return options
}
