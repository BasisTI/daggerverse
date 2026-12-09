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
	ChromeHeadlessShellVersion = "159.0.8154.59"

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

// withChromium instala as bibliotecas mínimas e o chrome-headless-shell (Chrome for Testing) numa
// versão fixa em /opt/chrome-headless-shell e exporta CHROME_BIN.
//
// Deve ser aplicada logo após From(m.Image), antes de caches, segredos e service bindings, para
// maximizar o reaproveitamento de camada no cache do BuildKit sem expor segredos ao apt-get/curl.
func withChromium(c *dagger.Container) *dagger.Container {
	installScript := fmt.Sprintf(`set -eu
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
unzip -q /tmp/chrome-headless-shell.zip -d /opt/chrome-headless-shell
rm -f /tmp/chrome-headless-shell.zip`, chromeHeadlessShellURL)

	return c.
		WithExec([]string{"sh", "-c", installScript}).
		WithEnvVariable("CHROME_BIN", ChromeBinPath)
}
