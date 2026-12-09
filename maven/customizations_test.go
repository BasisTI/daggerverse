package main

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"strconv"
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

func TestChromiumInstallScriptVerificaIntegridadeEAptGet(t *testing.T) {
	if len(ChromeHeadlessShellSHA256) != 64 {
		t.Fatalf("ChromeHeadlessShellSHA256 deve ter 64 dígitos hex, tem %d (%q)", len(ChromeHeadlessShellSHA256), ChromeHeadlessShellSHA256)
	}

	script := chromiumInstallScript()

	idxAptCheck := strings.Index(script, "command -v apt-get")
	idxAptUpdate := strings.Index(script, "apt-get update")
	if idxAptCheck < 0 {
		t.Fatal("script não verifica se apt-get existe na imagem")
	}
	if idxAptUpdate < 0 || idxAptCheck >= idxAptUpdate {
		t.Fatalf("verificação de apt-get (%d) deve ocorrer antes de apt-get update (%d)", idxAptCheck, idxAptUpdate)
	}

	idxHash := strings.Index(script, ChromeHeadlessShellSHA256)
	idxShaCheck := strings.Index(script, "sha256sum -c")
	idxUnzip := strings.Index(script, "unzip ")
	if idxHash < 0 || idxShaCheck < 0 {
		t.Fatal("script não verifica integridade do zip com sha256sum -c e ChromeHeadlessShellSHA256")
	}
	if idxUnzip < 0 || idxShaCheck >= idxUnzip {
		t.Fatalf("sha256sum -c (%d) deve rodar antes do unzip (%d)", idxShaCheck, idxUnzip)
	}
}

func TestAnalyzeFromReportsDesligaCustomizations(t *testing.T) {
	orig := &Maven{
		Image:          "maven:3.9.11-eclipse-temurin-25",
		UseDocker:      true,
		Customizations: []string{"chromium"},
	}
	got := orig.forReportAnalysis()
	if got.UseDocker {
		t.Error("forReportAnalysis manteve UseDocker = true")
	}
	if len(got.Customizations) != 0 {
		t.Errorf("forReportAnalysis manteve Customizations = %v, quer nil/vazio", got.Customizations)
	}
	if got.baseContainer != nil {
		t.Error("forReportAnalysis manteve baseContainer preenchido")
	}
	// Não muta o receiver original.
	if !orig.UseDocker || len(orig.Customizations) != 1 {
		t.Errorf("forReportAnalysis mutou o receiver original: UseDocker=%v Customizations=%v", orig.UseDocker, orig.Customizations)
	}
}

// checkNewBaseContainerOrder inspeciona o AST (sem comentários) de NewBaseContainer e garante
// que buildCustomizations é aplicada após From(m.Image) e ANTES do cache /root/.m2, NVD_API_KEY,
// withDocker e DOCKER_AUTH_CONFIG.
func checkNewBaseContainerOrder(filename string, src []byte) error {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, filename, src, 0)
	if err != nil {
		return fmt.Errorf("parse %s: %w", filename, err)
	}

	var fnBody *ast.BlockStmt
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if ok && fn.Name.Name == "NewBaseContainer" {
			fnBody = fn.Body
			break
		}
	}
	if fnBody == nil {
		return fmt.Errorf("função NewBaseContainer não encontrada em %s", filename)
	}

	var (
		posFrom       token.Pos
		posCust       token.Pos
		posMavenCache token.Pos
		posNvdSecret  token.Pos
		posWithDocker token.Pos
		posDockerAuth token.Pos
	)

	firstStringArg := func(call *ast.CallExpr) (string, bool) {
		if len(call.Args) == 0 {
			return "", false
		}
		lit, ok := call.Args[0].(*ast.BasicLit)
		if !ok || lit.Kind != token.STRING {
			return "", false
		}
		s, err := strconv.Unquote(lit.Value)
		if err != nil {
			return "", false
		}
		return s, true
	}

	ast.Inspect(fnBody, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.IndexExpr:
			if ident, ok := node.X.(*ast.Ident); ok && ident.Name == "buildCustomizations" && !posCust.IsValid() {
				posCust = node.Pos()
			}
		case *ast.CallExpr:
			sel, ok := node.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			switch sel.Sel.Name {
			case "From":
				if !posFrom.IsValid() {
					posFrom = node.Pos()
				}
			case "WithMountedCache":
				if arg, ok := firstStringArg(node); ok && arg == "/root/.m2" && !posMavenCache.IsValid() {
					posMavenCache = node.Pos()
				}
			case "WithSecretVariable":
				if arg, ok := firstStringArg(node); ok {
					if arg == "NVD_API_KEY" && !posNvdSecret.IsValid() {
						posNvdSecret = node.Pos()
					}
					if arg == "DOCKER_AUTH_CONFIG" && !posDockerAuth.IsValid() {
						posDockerAuth = node.Pos()
					}
				}
			case "withDocker":
				if !posWithDocker.IsValid() {
					posWithDocker = node.Pos()
				}
			}
		}
		return true
	})

	if !posFrom.IsValid() {
		return fmt.Errorf("chamada From(...) não encontrada em NewBaseContainer")
	}
	if !posCust.IsValid() {
		return fmt.Errorf("acesso a buildCustomizations[...] não encontrado em NewBaseContainer")
	}
	if posCust <= posFrom {
		return fmt.Errorf("buildCustomizations deve aparecer depois de From(m.Image)")
	}

	mustComeAfter := []struct {
		name string
		pos  token.Pos
	}{
		{`WithMountedCache("/root/.m2")`, posMavenCache},
		{`WithSecretVariable("NVD_API_KEY")`, posNvdSecret},
		{`withDocker(...)`, posWithDocker},
		{`WithSecretVariable("DOCKER_AUTH_CONFIG")`, posDockerAuth},
	}
	for _, m := range mustComeAfter {
		if !m.pos.IsValid() {
			return fmt.Errorf("%s não encontrada em NewBaseContainer", m.name)
		}
		if posCust >= m.pos {
			return fmt.Errorf("buildCustomizations deve aparecer ANTES de %s", m.name)
		}
	}
	return nil
}

// TestNewBaseContainerCustomizationsAntesDeSegredos garante pela ordem das chamadas no AST de
// NewBaseContainer que as customizações (como "chromium", que executa apt-get e curl) rodam logo
// após From(m.Image) e ANTES do cache /root/.m2, NVD_API_KEY, withDocker e DOCKER_AUTH_CONFIG.
func TestNewBaseContainerCustomizationsAntesDeSegredos(t *testing.T) {
	src, err := os.ReadFile("maven.go")
	if err != nil {
		t.Fatalf("ler maven.go: %v", err)
	}
	if err := checkNewBaseContainerOrder("maven.go", src); err != nil {
		t.Fatal(err)
	}
}

// TestNewBaseContainerOrderNaoEhEnganadoPorComentario prova que comentários citando
// buildCustomizations antes dos segredos não mascaram uma ordem invertida no código real.
func TestNewBaseContainerOrderNaoEhEnganadoPorComentario(t *testing.T) {
	invertedWithFakeComment := []byte(`package main
func (m *Maven) NewBaseContainer() *dagger.Container {
	container := dag.Container().From(m.Image)
	// Nota enganosa: buildCustomizations deveria estar aqui
	container = container.WithMountedCache("/root/.m2", nil)
	container = container.WithSecretVariable("NVD_API_KEY", m.NvdApiKey)
	container = m.withDocker(container)
	container = container.WithSecretVariable("DOCKER_AUTH_CONFIG", m.DockerAuthConfig)
	if fn, ok := buildCustomizations["chromium"]; ok {
		container = container.With(fn)
	}
	return container
}
`)
	err := checkNewBaseContainerOrder("fake.go", invertedWithFakeComment)
	if err == nil {
		t.Fatal("esperava falha quando buildCustomizations aparece só em comentário antes dos segredos e o código real está depois")
	}
	if !strings.Contains(err.Error(), "ANTES de") {
		t.Errorf("erro inesperado: %v", err)
	}
}
