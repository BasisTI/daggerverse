package main

import (
	"github.com/BasisTI/daggerverse/pipeline/sonarargs"
)

// buildSonarOptions renders the Maven command-line options required to execute Sonar analysis.
//
// O token NÃO entra na linha de comando: é injetado no container como variável secreta
// `SONAR_TOKEN` (suportada nativamente pelo sonar-maven-plugin), evitando exposição em
// `/proc/<pid>/cmdline`, traces e mensagens de `ExecError`.
func (m *Maven) buildSonarOptions(config *SonarConfig) []string {
	if config == nil {
		return nil
	}

	return sonarargs.BuildOptions(
		config.Host,
		"",
		config.ProjectKey,
		config.WaitForQualityGate,
		config.ExtraOptions,
	)
}
