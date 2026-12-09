package main

import (
	"context"
	"errors"
	"strings"
	"testing"

	"dagger/maven/internal/dagger"
)

// TestEngineChromiumCustomization prova no engine do Dagger que a customização "chromium"
// entrega um chrome-headless-shell funcional no contêiner base do Maven, com CHROME_BIN
// configurado e capaz de executar --version e --headless --no-sandbox --dump-dom.
//
// Roda sob o mesmo opt-in de maven/reuse_engine_test.go:
//
//	export TG278_ENGINE_TESTS=1
//	dagger run go test -v -run TestEngineChromiumCustomization ./...
func TestEngineChromiumCustomization(t *testing.T) {
	engineTest(t)
	ctx := context.Background()

	m := &Maven{
		Image:          mavenFixtureImage,
		Customizations: []string{"chromium"},
	}

	c := m.NewBaseContainer()

	chromeBin, err := c.EnvVariable(ctx, "CHROME_BIN")
	if err != nil {
		t.Fatalf("ler CHROME_BIN: %v", err)
	}
	if chromeBin != ChromeBinPath {
		t.Fatalf("CHROME_BIN = %q, quer %q", chromeBin, ChromeBinPath)
	}

	versionOut, err := c.WithExec([]string{"sh", "-c", `"$CHROME_BIN" --version`}).Stdout(ctx)
	if err != nil {
		t.Fatalf("$CHROME_BIN --version falhou: %v", err)
	}
	t.Logf("CHROME_BIN --version: %s", strings.TrimSpace(versionOut))
	if !strings.Contains(versionOut, ChromeHeadlessShellVersion) {
		t.Errorf("saída de --version = %q, esperava conter %q", versionOut, ChromeHeadlessShellVersion)
	}

	html := `<!doctype html><html><head><meta charset="utf-8"></head><body><pre id="resultado">ok-chromium</pre></body></html>`
	domOut, err := c.
		WithNewFile("/tmp/pagina-teste.html", html).
		WithExec([]string{
			"sh", "-c",
			`"$CHROME_BIN" --headless --no-sandbox --disable-gpu --dump-dom file:///tmp/pagina-teste.html`,
		}).
		Stdout(ctx)
	if err != nil {
		t.Fatalf("$CHROME_BIN --dump-dom falhou: %v", err)
	}
	if !strings.Contains(domOut, `<pre id="resultado">ok-chromium</pre>`) {
		t.Errorf("DOM retornado não contém o elemento esperado:\n%s", domOut)
	}
}

// TestEngineChromiumCustomizationSemAptGet prova no engine que uma imagem sem apt-get (ex.: Alpine)
// falha cedo com mensagem explícita em português, sem despejar erro opaco de comando ausente.
func TestEngineChromiumCustomizationSemAptGet(t *testing.T) {
	engineTest(t)
	ctx := context.Background()

	m := &Maven{
		Image:          "alpine:3.21",
		Customizations: []string{"chromium"},
	}

	_, err := m.NewBaseContainer().Sync(ctx)
	if err == nil {
		t.Fatal("esperava erro ao aplicar chromium em imagem sem apt-get, obteve nil")
	}
	var execErr *dagger.ExecError
	if !errors.As(err, &execErr) {
		t.Fatalf("esperava *dagger.ExecError, obteve %T: %v", err, err)
	}
	if !strings.Contains(execErr.Stderr, "exige uma imagem base Debian/Ubuntu com apt-get") {
		t.Errorf("stderr = %q, esperava mensagem clara sobre apt-get", execErr.Stderr)
	}
}
