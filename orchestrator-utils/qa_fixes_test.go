package main

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestValidateCleanRemoteURL(t *testing.T) {
	if err := validateCleanRemoteURL("https://git.basis.com.br/grupo/repo.git"); err != nil {
		t.Fatalf("URL limpa deveria ser aceita: %v", err)
	}
	if err := validateCleanRemoteURL("https://oauth2:glpat-123@git.basis.com.br/grupo/repo.git"); err == nil {
		t.Fatal("URL com credenciais embutidas deveria ser rejeitada")
	}
	if err := validateCleanRemoteURL(""); err == nil {
		t.Fatal("URL vazia deveria ser rejeitada")
	}
}

func TestMatchChangedProjectsRespeitaFronteiraDeDiretorio(t *testing.T) {
	paths := map[string]string{
		"mte":    "scrapers/mte",
		"mte_v2": "scrapers/mte_v2",
	}
	got := matchChangedProjects([]string{"scrapers/mte_v2/main.py", "scrapers/mte.md"}, paths)
	want := []string{"mte_v2"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("matchChangedProjects = %v, quer %v", got, want)
	}
}

func TestReplaceImageTag(t *testing.T) {
	cases := map[string]string{
		"reg.local/g/app:sha-abc123@sha256:deadbeef": "reg.local/g/app:2026.11.29.1",
		"reg.local:5000/g/app:sha-abc123":            "reg.local:5000/g/app:2026.11.29.1",
		"reg.local:5000/g/app":                       "reg.local:5000/g/app:2026.11.29.1",
	}
	for in, want := range cases {
		if got := replaceImageTag(in, "2026.11.29.1"); got != want {
			t.Errorf("replaceImageTag(%q) = %q, quer %q", in, got, want)
		}
	}
}

func TestBumpPomVersionNaoCorrompeParentVersion(t *testing.T) {
	pom := `<project>
  <parent>
    <groupId>br.com.basis</groupId>
    <artifactId>pai</artifactId>
    <version>1.0.0</version>
  </parent>
  <artifactId>filho</artifactId>
  <version>1.0.0</version>
</project>`
	got, err := bumpPomVersion(pom, "2026.11.29.1")
	if err != nil {
		t.Fatalf("bumpPomVersion: %v", err)
	}
	if !strings.Contains(got, "<artifactId>pai</artifactId>\n    <version>1.0.0</version>") {
		t.Errorf("<parent><version> foi alterado indevidamente:\n%s", got)
	}
	if !strings.Contains(got, "<artifactId>filho</artifactId>\n  <version>2026.11.29.1</version>") {
		t.Errorf("<project><version> não foi atualizado:\n%s", got)
	}
}

func TestBumpPackageJsonVersionIgnoraScriptsVersion(t *testing.T) {
	pkg := `{
  "name": "web",
  "scripts": {
    "version": "echo 1.0.0"
  },
  "dependencies": {
    "foo": "1.0.0"
  },
  "version": "1.0.0"
}`
	got, err := bumpPackageJsonVersion(pkg, "2026.11.29.1")
	if err != nil {
		t.Fatalf("bumpPackageJsonVersion: %v", err)
	}
	if !strings.Contains(got, `"foo": "1.0.0"`) {
		t.Errorf("dependência foo foi alterada indevidamente:\n%s", got)
	}
	if !strings.Contains(got, `"version": "2026.11.29.1"`) {
		t.Errorf("version top-level não foi atualizada:\n%s", got)
	}
}

func TestBumpPyprojectVersionAspasSimples(t *testing.T) {
	py := "[project]\nname = 'app'\ndescription = '1.0.0'\nversion = '1.0.0'\n"
	got, err := bumpPyprojectVersion(py, "2026.11.29.1")
	if err != nil {
		t.Fatalf("bumpPyprojectVersion: %v", err)
	}
	if !strings.Contains(got, "description = '1.0.0'") {
		t.Errorf("description foi alterada indevidamente:\n%s", got)
	}
	if !strings.Contains(got, "version = '2026.11.29.1'") {
		t.Errorf("version com aspas simples não foi atualizada:\n%s", got)
	}
}

func TestIsFatalRegistryError(t *testing.T) {
	if !isFatalRegistryError(errors.New("UNAUTHORIZED: authentication required")) {
		t.Error("UNAUTHORIZED deveria ser fatal")
	}
	if !isFatalRegistryError(errors.New("x509: certificate signed by unknown authority")) {
		t.Error("erro TLS deveria ser fatal")
	}
	if isFatalRegistryError(errors.New("MANIFEST_UNKNOWN: manifest unknown")) {
		t.Error("MANIFEST_UNKNOWN não é fatal (deve aguardar publicação)")
	}
}
