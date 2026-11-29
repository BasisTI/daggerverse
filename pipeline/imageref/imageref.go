// Package imageref centraliza a montagem de referências de imagem no registry
// e dos labels OCI aplicados às imagens publicadas.
package imageref

import (
	"strings"
	"time"
)

// DefaultTag é usada quando nenhuma tag é informada, reproduzindo o
// `imageReference("latest")` dos módulos npm/uv.
const DefaultTag = "latest"

// Ref monta a referência completa da imagem: "<registry>/<group>/<image>:<tag>".
//
// Segmentos vazios são omitidos, barras extras nas fronteiras de cada segmento
// são removidas e tag vazia cai em DefaultTag.
func Ref(registry, group, image, tag string) string {
	ref := strings.Trim(strings.TrimSpace(registry), "/")
	if g := strings.Trim(strings.TrimSpace(group), "/"); g != "" {
		ref = join(ref, g)
	}
	if img := strings.Trim(strings.TrimSpace(image), "/"); img != "" {
		ref = join(ref, img)
	}
	t := strings.TrimSpace(tag)
	if t == "" {
		t = DefaultTag
	}
	return ref + ":" + t
}

func join(base, segment string) string {
	if base == "" {
		return segment
	}
	return base + "/" + segment
}

// OCILabels devolve os labels org.opencontainers.image.* aplicados às imagens
// publicadas pelos módulos npm, uv e maven (via -Djib.container.labels):
// version, created (RFC3339, momento da chamada) e revision — este último
// apenas quando commitSha não é vazio.
func OCILabels(commitSha, version string) map[string]string {
	labels := map[string]string{
		"org.opencontainers.image.version": version,
		"org.opencontainers.image.created": time.Now().Format(time.RFC3339),
	}
	if commitSha != "" {
		labels["org.opencontainers.image.revision"] = commitSha
	}
	return labels
}
