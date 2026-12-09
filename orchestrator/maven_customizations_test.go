package main

import (
	"reflect"
	"strings"
	"testing"

	"github.com/BasisTI/daggerverse/pipeline/config"
)

func TestMavenOptsLevaCustomizations(t *testing.T) {
	rt := config.ResolvedTarget{
		MavenImage:     "maven:3.9.11-eclipse-temurin-25",
		Customizations: []string{"chromium"},
	}
	opts := mavenOpts(rt, nil, registryCredential{})
	if !reflect.DeepEqual(opts.Customizations, []string{"chromium"}) {
		t.Fatalf("mavenOpts.Customizations = %v, quer [chromium]", opts.Customizations)
	}
}

func TestRenderTypeFieldsMavenCustomizations(t *testing.T) {
	var sb strings.Builder
	rt := config.ResolvedTarget{
		Type:           config.TypeMaven,
		MavenImage:     "maven:3.9.11-eclipse-temurin-25",
		Customizations: []string{"chromium"},
	}
	renderTypeFields(&sb, rt, config.TypeMaven)
	out := sb.String()
	if !strings.Contains(out, "customiz.:    chromium") {
		t.Errorf("renderTypeFields(maven) não imprimiu customiz.: chromium:\n%s", out)
	}
}

func TestInvalidCustomizationsFailValidation(t *testing.T) {
	cases := []struct {
		name    string
		toml    string
		wantErr string
	}{
		{
			name: "firefox em maven",
			toml: `
schema-version = 1
[project]
group = "liven"
[targets.painel]
type = "maven"
customizations = ["firefox"]
`,
			wantErr: `customization "firefox" inválida para o tipo "maven"`,
		},
		{
			name: "chromium em npm",
			toml: `
schema-version = 1
[project]
group = "liven"
[targets.frontend]
type = "npm"
customizations = ["chromium"]
`,
			wantErr: `customizations não é suportado para o tipo "npm"`,
		},
		{
			name: "chromium em uv",
			toml: `
schema-version = 1
[project]
group = "liven"
[targets.etl]
type = "uv"
customizations = ["chromium"]
`,
			wantErr: `customization "chromium" inválida para o tipo "uv"`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := config.Load([]byte(tc.toml))
			if err == nil {
				t.Fatalf("esperava erro contendo %q, obteve nil", tc.wantErr)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("erro = %q, esperava conter %q", err.Error(), tc.wantErr)
			}
		})
	}
}
