package main

import (
	"fmt"

	"dagger/maven/internal/dagger"
)

const (
	// ChromeHeadlessShellVersion fixa a versão do chrome-headless-shell baixada do índice
	// oficial do Chrome for Testing (canal Stable de
	// https://googlechromelabs.github.io/chrome-for-testing/last-known-good-versions-with-downloads.json,
	// consultado em 2026-12-09, revisão 1739869).
	//
	// Escopo suportado: exclusivamente linux/amd64 (artefato linux64; arm64 não é suportado) e
	// imagens base Debian/Ubuntu rodando como root (como maven:3.9.11-eclipse-temurin-{21,25}).
	ChromeHeadlessShellVersion = "159.0.8154.59"

	// ChromeHeadlessShellSHA256 é o hash SHA-256 do arquivo oficial
	// chrome-headless-shell-linux64.zip da versão ChromeHeadlessShellVersion, calculado com
	// `sha256sum` sobre o download direto de chromeHeadlessShellURL em 2026-12-09.
	ChromeHeadlessShellSHA256 = "175781202ddace36fc99c5f7ea3d610bb43a6e0bebe318ac61fd4480b0d3f693"

	// ChromeBinPath é o caminho do executável extraído pela customização "chromium",
	// exportado no contêiner base como CHROME_BIN.
	ChromeBinPath = "/opt/chrome-headless-shell/chrome-headless-shell-linux64/chrome-headless-shell"

	chromeHeadlessShellURL = "https://storage.googleapis.com/chrome-for-testing-public/" +
		ChromeHeadlessShellVersion + "/linux64/chrome-headless-shell-linux64.zip"
)

var buildCustomizations = map[string]dagger.WithContainerFunc{
	"chromium": withChromium,
}

// validateCustomizations rejeita customizações desconhecidas no módulo maven, em vez de ignorá-las
// em silêncio.
func validateCustomizations(customizations []string) error {
	for _, name := range customizations {
		if _, ok := buildCustomizations[name]; !ok {
			return fmt.Errorf("customization %q desconhecida para o módulo maven (válidas: chromium)", name)
		}
	}
	return nil
}

// chromiumInstallScript devolve o script shell que instala as libs mínimas e o
// chrome-headless-shell verificado por SHA-256. Requer imagem Debian/Ubuntu com apt-get rodando
// como root em linux/amd64.
func chromiumInstallScript() string {
	return fmt.Sprintf(`set -eu
if ! command -v apt-get >/dev/null 2>&1; then
	echo "customização chromium exige uma imagem base Debian/Ubuntu com apt-get (imagem Alpine não é suportada)" >&2
	exit 1
fi
export DEBIAN_FRONTEND=noninteractive
apt-get update
if apt-cache show libasound2t64 2>/dev/null | grep -q '^Package: libasound2t64$'; then
	ASOUND_PKG=libasound2t64
else
	ASOUND_PKG=libasound2
fi
apt-get install -y --no-install-recommends \
	libnss3 libatk1.0-0 libatk-bridge2.0-0 libcups2 libdrm2 libxkbcommon0 \
	libxcomposite1 libxdamage1 libxfixes3 libxrandr2 libgbm1 "$ASOUND_PKG" \
	libpango-1.0-0 libcairo2 fonts-liberation ca-certificates curl unzip
rm -rf /var/lib/apt/lists/*
mkdir -p /opt/chrome-headless-shell
curl -fsSL %q -o /tmp/chrome-headless-shell.zip
printf '%%s  %%s\n' %q /tmp/chrome-headless-shell.zip | sha256sum -c -
unzip -q /tmp/chrome-headless-shell.zip -d /opt/chrome-headless-shell
rm -f /tmp/chrome-headless-shell.zip`, chromeHeadlessShellURL, ChromeHeadlessShellSHA256)
}

// withChromium instala as bibliotecas mínimas e o chrome-headless-shell (Chrome for Testing) numa
// versão fixa em /opt/chrome-headless-shell e exporta CHROME_BIN.
//
// Deve ser aplicada logo após From(m.Image), antes de caches, segredos e service bindings, para
// maximizar o reaproveitamento de camada no cache do BuildKit sem expor segredos ao apt-get/curl.
func withChromium(c *dagger.Container) *dagger.Container {
	return c.
		WithExec([]string{"sh", "-c", chromiumInstallScript()}).
		WithEnvVariable("CHROME_BIN", ChromeBinPath)
}
