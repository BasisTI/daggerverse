package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"strings"
	"testing"
)

func TestValidateCustomizations(t *testing.T) {
	for _, valid := range [][]string{nil, {}, {"chromium"}} {
		if err := validateCustomizations(valid); err != nil {
			t.Errorf("validateCustomizations(%v) retornou erro inesperado: %v", valid, err)
		}
	}

	for _, invalid := range [][]string{{"firefox"}, {"dbt"}, {""}, {"chromium", "desconhecida"}} {
		err := validateCustomizations(invalid)
		if err == nil {
			t.Errorf("validateCustomizations(%v) deveria retornar erro, obteve nil", invalid)
			continue
		}
		if !strings.Contains(err.Error(), "desconhecida") {
			t.Errorf("erro = %q, esperava mencionar customization desconhecida", err.Error())
		}
	}
}

// TestNewBaseContainerCustomizationsAntesDeSegredos garante pela ordem das chamadas em
// NewBaseContainer que as customizações (como "chromium", que executa apt-get e curl) rodam logo
// após From(m.Image) e ANTES do cache /root/.m2, NVD_API_KEY, withDocker e DOCKER_AUTH_CONFIG.
// Inverter a ordem exporia segredos ao apt-get/curl e quebraria o cache da camada.
func TestNewBaseContainerCustomizationsAntesDeSegredos(t *testing.T) {
	src, err := os.ReadFile("maven.go")
	if err != nil {
		t.Fatalf("ler maven.go: %v", err)
	}
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "maven.go", src, 0)
	if err != nil {
		t.Fatalf("parse maven.go: %v", err)
	}

	var body string
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if ok && fn.Name.Name == "NewBaseContainer" {
			start := fset.Position(fn.Body.Pos()).Offset
			end := fset.Position(fn.Body.End()).Offset
			body = string(src[start:end])
			break
		}
	}
	if body == "" {
		t.Fatal("função NewBaseContainer não encontrada em maven.go")
	}

	idxFrom := strings.Index(body, "From(m.Image)")
	idxCust := strings.Index(body, "buildCustomizations")
	if idxFrom < 0 {
		t.Fatal("From(m.Image) não encontrado em NewBaseContainer")
	}
	if idxCust < 0 {
		t.Fatal("aplicação de buildCustomizations não encontrada em NewBaseContainer")
	}
	if idxCust <= idxFrom {
		t.Fatalf("buildCustomizations (%d) deve aparecer depois de From(m.Image) (%d)", idxCust, idxFrom)
	}

	mustComeAfter := []string{
		`WithMountedCache("/root/.m2"`,
		`WithSecretVariable("NVD_API_KEY"`,
		`m.withDocker(`,
		`WithSecretVariable("DOCKER_AUTH_CONFIG"`,
	}
	for _, marker := range mustComeAfter {
		idx := strings.Index(body, marker)
		if idx < 0 {
			t.Fatalf("%s não encontrado em NewBaseContainer", marker)
		}
		if idxCust >= idx {
			t.Errorf("buildCustomizations (%d) deve aparecer ANTES de %s (%d)", idxCust, marker, idx)
		}
	}
}
