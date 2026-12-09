package config

import (
	"fmt"
	"path"
	"sort"
	"strings"
)

// validTypes é o conjunto de tipos de target aceitos.
var validTypes = map[TargetType]bool{
	TypeMaven:      true,
	TypeNpm:        true,
	TypeUv:         true,
	TypeDockerfile: true,
	TypeCustom:     true,
}

// validQualityTypes é o conjunto de tipos aceitos em `quality-type`: apenas os
// que têm build system capaz de rodar testes e análise estática. `dockerfile` e
// `custom` ficam de fora por definição — declarar um deles seria o mesmo que não
// declarar nada.
var validQualityTypes = map[TargetType]bool{
	TypeMaven: true,
	TypeNpm:   true,
	TypeUv:    true,
}

var validVersionTypes = map[string]bool{
	"plain": true,
}

// validCustomizations define as customizações aceitas por tipo efetivo de
// build/quality (ver EffectiveQualityType).
var validCustomizations = map[TargetType]map[string]bool{
	TypeMaven: {
		"chromium": true,
	},
	TypeUv: {
		"dbt": true,
		"dlt": true,
	},
}

func sortedKeys(m map[string]bool) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func isStructuredVersionFile(filename string) bool {
	switch path.Base(filename) {
	case VersionFileMaven, VersionFileNpm, VersionFileUv:
		return true
	default:
		return false
	}
}

// Validate checa as invariantes do schema v1.
//
// Regras:
//   - schema-version deve ser 1;
//   - project.group não pode ser vazio;
//   - deve haver ao menos um target;
//   - todo target precisa de um type válido;
//   - quality-type, quando presente, precisa ser maven, npm ou uv, e exige sonar = true;
//   - sonar = true exige um tipo efetivo de quality com build system (ver EffectiveQualityType);
//   - sonar-project-key exige sonar = true, e as chaves efetivas devem ser únicas;
//   - reactor = true exige module não vazio;
//   - version-type, quando presente, precisa ser "plain" e exige version-file explícito;
//   - pom.xml, package.json e pyproject.toml inferem o formato e rejeitam version-type;
//   - outros nomes de version-file exigem version-type = "plain";
//   - customizations só é suportado em tipos efetivos maven ("chromium") e uv ("dbt", "dlt");
//   - os nomes de imagem efetivos devem ser únicos entre os targets.
func (c *Config) Validate() error {
	var errs []string

	if c.SchemaVersion != SchemaVersion {
		errs = append(errs, fmt.Sprintf("schema-version inválido: %d (esperado %d)", c.SchemaVersion, SchemaVersion))
	}

	if strings.TrimSpace(c.Project.Group) == "" {
		errs = append(errs, "project.group é obrigatório")
	}

	if len(c.Targets) == 0 {
		errs = append(errs, "é necessário ao menos um target em [targets.<nome>]")
	}

	seenImages := make(map[string]string, len(c.Targets))
	seenSonarKeys := make(map[string]string, len(c.Targets))
	for _, name := range c.TargetNames() {
		t := c.Targets[name]

		if strings.TrimSpace(name) == "" {
			errs = append(errs, "nome de target vazio")
			continue
		}
		if strings.Contains(name, "##trigger") {
			errs = append(errs, fmt.Sprintf("target %q: nome não pode conter o separador reservado \"##trigger\"", name))
		}

		switch {
		case t.Type == "":
			errs = append(errs, fmt.Sprintf("target %q: type é obrigatório", name))
		case !validTypes[t.Type]:
			errs = append(errs, fmt.Sprintf("target %q: type %q inválido (válidos: maven, npm, uv, dockerfile, custom)", name, t.Type))
		}

		if t.QualityType != "" {
			if !validQualityTypes[t.QualityType] {
				errs = append(errs, fmt.Sprintf(
					"target %q: quality-type %q inválido (válidos: maven, npm, uv) — "+
						"quality-type nomeia o build system que roda os testes e a análise estática do código",
					name, t.QualityType))
			}
			if !t.Sonar {
				errs = append(errs, fmt.Sprintf(
					"target %q: quality-type só faz sentido com sonar = true — "+
						"remova o campo ou ligue o sonar", name))
			}
		}

		if t.Sonar && !validQualityTypes[c.EffectiveQualityType(name)] {
			switch c.EffectiveQualityType(name) {
			case TypeDockerfile:
				errs = append(errs, fmt.Sprintf(
					"target %q: sonar = true em type = \"dockerfile\" exige quality-type — "+
						"o Dockerfile diz como a imagem é construída, não com que build system o código é "+
						"analisado; declare quality-type = \"maven\" | \"npm\" | \"uv\"", name))
			default:
				errs = append(errs, fmt.Sprintf(
					"target %q: sonar = true em type = %q exige quality-type = \"maven\" | \"npm\" | \"uv\"",
					name, t.Type))
			}
		}

		if strings.TrimSpace(t.SonarProjectKey) != "" && !t.Sonar {
			errs = append(errs, fmt.Sprintf(
				"target %q: sonar-project-key só faz sentido com sonar = true — "+
					"remova o campo ou ligue o sonar", name))
		}

		// A chave é o identificador do projeto no servidor: duas iguais fariam
		// dois targets escreverem a mesma análise, um sobrescrevendo o outro.
		if t.Sonar {
			key := c.EffectiveSonarProjectKey(name)
			if prev, dup := seenSonarKeys[key]; dup {
				errs = append(errs, fmt.Sprintf(
					"sonar-project-key %q duplicada entre os targets %q e %q", key, prev, name))
			} else {
				seenSonarKeys[key] = name
			}
		}

		if t.Reactor && strings.TrimSpace(t.Module) == "" {
			errs = append(errs, fmt.Sprintf("target %q: reactor = true exige module não vazio", name))
		}

		versionFile := strings.TrimSpace(t.VersionFile)
		if t.VersionType != "" {
			if !validVersionTypes[t.VersionType] {
				errs = append(errs, fmt.Sprintf(
					"target %q: version-type %q inválido (válido: plain)", name, t.VersionType))
			}
			if versionFile == "" {
				errs = append(errs, fmt.Sprintf(
					"target %q: version-type exige version-file explícito", name))
			}
		}
		if versionFile != "" {
			if isStructuredVersionFile(versionFile) {
				if t.VersionType != "" {
					errs = append(errs, fmt.Sprintf(
						"target %q: version-type não é permitido para %s; o formato é inferido pelo nome do arquivo",
						name, path.Base(versionFile)))
				}
			} else if t.VersionType == "" {
				errs = append(errs, fmt.Sprintf(
					"target %q: version-file %q exige version-type = \"plain\"",
					name, versionFile))
			}
		}

		if len(t.Customizations) > 0 {
			effType := c.EffectiveQualityType(name)
			allowed, supported := validCustomizations[effType]
			if !supported {
				errs = append(errs, fmt.Sprintf(
					"target %q: customizations não é suportado para o tipo %q (suportado em maven e uv)",
					name, effType))
			} else {
				validList := strings.Join(sortedKeys(allowed), ", ")
				for _, cust := range t.Customizations {
					if !allowed[cust] {
						errs = append(errs, fmt.Sprintf(
							"target %q: customization %q inválida para o tipo %q (válidas: %s)",
							name, cust, effType, validList))
					}
				}
			}
		}

		img := c.EffectiveImage(name)
		if prev, dup := seenImages[img]; dup {
			errs = append(errs, fmt.Sprintf("imagem %q duplicada entre os targets %q e %q", img, prev, name))
			continue
		}
		seenImages[img] = name
	}

	if len(errs) > 0 {
		return fmt.Errorf("configuração de pipeline inválida:\n  - %s", strings.Join(errs, "\n  - "))
	}
	return nil
}
