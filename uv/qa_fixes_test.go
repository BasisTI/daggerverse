package main

import (
	"strings"
	"testing"
)

func TestBuildSonarOptionsOmiteTokenDaCLI(t *testing.T) {
	u := &Uv{}
	opts, err := u.buildSonarOptions(&SonarConfig{
		Host:               "https://sonar.basis.com.br",
		ProjectKey:         "app-py",
		WaitForQualityGate: true,
	})
	if err != nil {
		t.Fatalf("buildSonarOptions: %v", err)
	}
	for _, opt := range opts {
		if strings.HasPrefix(opt, "-Dsonar.token=") {
			t.Errorf("token não pode ir na linha de comando: %q", opt)
		}
	}
}

func TestBuildSonarOptionsRejeitaConfigNil(t *testing.T) {
	u := &Uv{}
	if _, err := u.buildSonarOptions(nil); err == nil {
		t.Fatal("esperava erro quando SonarConfig é nil")
	}
}

func TestParsePyProjectRetornaErroEmTOMLInvalido(t *testing.T) {
	if _, err := parsePyProject("[project\nversion = "); err == nil {
		t.Fatal("esperava erro em TOML inválido em vez de panic")
	}
	cfg, err := parsePyProject("[project]\nname = \"demo\"\nversion = \"2026.11.29.1\"\n")
	if err != nil {
		t.Fatalf("parsePyProject válido falhou: %v", err)
	}
	if cfg.Project.Version != "2026.11.29.1" {
		t.Errorf("version = %q, quer 2026.11.29.1", cfg.Project.Version)
	}
}
