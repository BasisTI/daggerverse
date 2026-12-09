// Dagger module to build maven Projects
package main

import (
	"context"
	"dagger/maven/internal/dagger"
	"encoding/xml"
	"fmt"
	"strings"
)

// DefaultMavenCacheName identifies the cache volume used for the Maven local repository.
const (
	DefaultMavenCacheName = "maven-cache"
	// BaseWorkdir is the working directory inside the container where builds are executed.
	BaseWorkdir = "/app"
	// RevisionPlaceholder is the CI-friendly versioning placeholder a reactor parent POM declares
	// as its <version>. The real value lives in the <revision> property and is overridden per build
	// with -Drevision=<version>, which is what flatten-maven-plugin resolves at install time.
	RevisionPlaceholder = "${revision}"
)

var DefaultDockerHosts = []string{"registry-1.docker.io", "registry.hub.docker.com", "quay.io", "ghcr.io"}

type pomProject struct {
	// XMLName is used to ensure we're parsing the <project> element.
	XMLName xml.Name `xml:"project"`
	// Version captures the content of the <version> tag.
	Version string `xml:"version"`
	// Properties captures the <properties> block, needed to resolve ${revision} versions.
	Properties struct {
		Revision string `xml:"revision"`
	} `xml:"properties"`
}

// Maven models the configuration and reusable container used to run Maven-based builds.
type Maven struct {
	// image for executing Builds
	Image string
	// Use Maven Wrapper
	UseMvnw bool
	// Use Cache for Maven repository
	UseCache bool
	// Use default maven parameters for CI builds
	UseDefaultCiOptions bool
	// Extra maven options, for example properties: "-Dmyprop=1"
	ExtraOptions []string
	// Build the target module from the reactor root instead of in isolation
	ReactorMode bool
	// Container used to run the builds
	baseContainer *dagger.Container
	UseJib        bool
	// Bind a Docker daemon to the build, for test suites that use Testcontainers
	UseDocker bool
	// Version of sonar-maven-plugin used for the analysis
	SonarPluginVersion string
	// API key exported to the build as NVD_API_KEY, for OWASP Dependency-Check
	NvdApiKey *dagger.Secret
	// DockerAuthConfig is the DOCKER_AUTH_CONFIG the Testcontainers of the build authenticate their
	// pulls with: the registry credential, for the registry host only. Nil without a credential.
	DockerAuthConfig *dagger.Secret
	// Customizations lista customizações aplicadas ao contêiner base do Maven. Valores válidos: "chromium".
	Customizations []string
}

// DefaultSonarPluginVersion is the sonar-maven-plugin release the analysis runs with.
//
// It is pinned on purpose. Resolving the newest release at build time would let a SonarSource
// release break every pipeline overnight, without a commit anywhere -- and the scanner has to stay
// compatible with the server, which upgrades on its own schedule. Bumping this is a deliberate act,
// visible in the diff and testable against the server first.
//
// Projects that need a different one set `sonar-plugin-version` in ci/pipeline.toml, under
// [defaults.maven] or on the target.
const DefaultSonarPluginVersion = "5.7.0.6970"

// DefaultMvnCiOptions lists the flags automatically added when UseDefaultCiOptions is enabled.
var DefaultMvnCiOptions = []string{"--batch-mode", "--errors", "-Dmaven.test.failure.ignore=true"}

// New constructs a Maven helper ready to execute builds with the provided base options.
func New(
	ctx context.Context,
	// image for executing Builds. The default is deliberately not the -alpine variant: alpine is
	// musl-based and the node binary frontend-maven-plugin downloads is glibc-linked, so frontend
	// builds die on it.
	// +default="maven:3.9.11-eclipse-temurin-21"
	buildImage string,
	// Use Maven Wrapper
	// +default=false
	useMvnw bool,
	// Use Cache for Maven repository (true recommended)
	// +default=true
	useCache bool,
	// Use default maven parameters for CI builds
	// +default=true
	useDefaultCiOptions bool,
	// Extra maven options, for example properties: "-Dmyprop=1"
	// +optional
	extraOptions []string,
	// Build the target module from the reactor root, with -pl and -am, instead of mounting the
	// module alone. Required by multi-module projects whose modules depend on sibling modules, and
	// by parents that version themselves through a revision property.
	// +default=false
	reactorMode bool,
	// +default=true
	useJib bool,
	// Bind a Docker daemon to the build. Required by test suites that use Testcontainers: the
	// Maven image ships no daemon, and without one they fail with "Could not find a valid Docker
	// environment". Off by default because it costs a dind container per build.
	// +default=false
	useDocker bool,
	// Version of sonar-maven-plugin to run the analysis with. Pinned so a SonarSource release
	// cannot break the pipelines without a commit, and so the scanner stays compatible with the
	// server the org actually runs.
	// +default="5.7.0.6970"
	sonarPluginVersion string,
	// API key for the NVD API, exported to the build container as NVD_API_KEY.
	//
	// It exists because dependency-check-maven 13+ refuses to query the NVD without a key and
	// aborts the goal, which fails the whole `mvn verify`. The build container is hermetic: a
	// variable set on the CI job does not reach it, so the key has to be handed in explicitly.
	//
	// Passed as a Secret, not a string: Dagger keeps it out of the operation graph and out of
	// the logs, and WithSecretVariable never bakes it into a layer.
	// +optional
	nvdApiKey *dagger.Secret,
	// Host of the registry the registry credential belongs to (e.g. basis-registry.basis.com.br).
	// Testcontainers authenticates its image pulls on this host and on no other.
	// +optional
	registryHost string,
	// User of the registry credential. See registryPassword.
	// +optional
	registryUser string,
	// Password of the registry credential.
	//
	// With useDocker, the Testcontainers of the build pull test images from the private registry
	// with it: the daemon the module binds is a fresh dind with no login, and a `docker login` on
	// the runner does not reach it, so such a pull fails with "no basic auth credentials". The
	// credential is handed over as DOCKER_AUTH_CONFIG, limited to registryHost, in a secret
	// variable of the build container -- never in clear text in the environment, the logs or the
	// image.
	//
	// Optional: without it, or without useDocker, nothing changes.
	// +optional
	registryPassword *dagger.Secret,
	// Build container customizations. Valid values: "chromium".
	// +optional
	customizations []string) (*Maven, error) {
	if err := validateCustomizations(customizations); err != nil {
		return nil, err
	}
	m := &Maven{
		Image:               buildImage,
		UseMvnw:             useMvnw,
		UseCache:            useCache,
		UseDefaultCiOptions: useDefaultCiOptions,
		ExtraOptions:        extraOptions,
		ReactorMode:         reactorMode,
		UseJib:              useJib,
		UseDocker:           useDocker,
		SonarPluginVersion:  sonarPluginVersion,
		NvdApiKey:           nvdApiKey,
		Customizations:      customizations,
	}
	if m.SonarPluginVersion == "" {
		m.SonarPluginVersion = DefaultSonarPluginVersion
	}
	if useDocker && registryPassword != nil {
		auth, err := dockerAuthConfig(ctx, registryHost, registryUser, registryPassword)
		if err != nil {
			return nil, err
		}
		m.DockerAuthConfig = auth
	}
	return m, nil
}

// NewBaseContainer initializes the base container with customizations, caches and the optional Docker daemon.
func (m *Maven) NewBaseContainer() *dagger.Container {
	container := dag.Container().From(m.Image)
	applied := make(map[string]bool, len(m.Customizations))
	for _, name := range m.Customizations {
		if applied[name] {
			continue
		}
		if fn, ok := buildCustomizations[name]; ok {
			container = container.With(fn)
			applied[name] = true
		}
	}
	container = container.WithWorkdir(BaseWorkdir)
	if m.UseCache {
		container = container.WithMountedCache("/root/.m2", dag.CacheVolume(DefaultMavenCacheName))
	}
	if m.NvdApiKey != nil {
		container = container.WithSecretVariable("NVD_API_KEY", m.NvdApiKey)
	}
	if m.UseDocker {
		container = m.withDocker(container)
		if m.DockerAuthConfig != nil {
			container = container.WithSecretVariable("DOCKER_AUTH_CONFIG", m.DockerAuthConfig)
		}
	}
	return container
}

// Container ensures a base container exists and returns it for further customization.
func (m *Maven) Container() *dagger.Container {
	if m.baseContainer == nil {
		m.baseContainer = m.NewBaseContainer()
	}
	return m.baseContainer
}

func (m *Maven) getFullMvnCommand(goals []string) []string {
	return m.getFullMvnModuleCommand(nil, goals)
}

func (m *Maven) getFullMvnModuleCommand(moduleOptions []string, goals []string) []string {
	var execCmd []string
	if m.UseMvnw {
		execCmd = append(execCmd, "./mvnw")
	} else {
		execCmd = append(execCmd, "mvn")
	}
	if m.UseDefaultCiOptions {
		execCmd = append(execCmd, DefaultMvnCiOptions...)
	}
	if m.ExtraOptions != nil {
		execCmd = append(execCmd, m.ExtraOptions...)
	}
	if moduleOptions != nil {
		execCmd = append(execCmd, moduleOptions...)
	}
	return append(execCmd, goals...)
}

// GetVersion reads pom.xml from the given directory and returns the project version.
//
// In reactor mode the directory is the reactor root, so the POM read here is the parent that
// declares the version for the whole build; a <version>${revision}</version> there is resolved
// against the <revision> property, which is where CI-friendly reactors keep the actual number.
func (m *Maven) GetVersion(ctx context.Context, moduleDir *dagger.Directory) (string, error) {
	if moduleDir == nil {
		return "", fmt.Errorf("cannot get version: maven directory is not set")
	}
	project, err := m.readProject(ctx, moduleDir.File("pom.xml"))
	if err != nil {
		return "", err
	}
	version := strings.TrimSpace(project.Version)
	if version == "" {
		return "", fmt.Errorf("could not find a <version> tag inside the <project> tag in pom.xml")
	}
	if m.ReactorMode && version == RevisionPlaceholder {
		revision := strings.TrimSpace(project.Properties.Revision)
		if revision == "" {
			return "", fmt.Errorf(
				"pom.xml declares <version>%s</version> but no <revision> property under <properties>",
				RevisionPlaceholder)
		}
		return revision, nil
	}
	return version, nil
}

// GetVersionOrDefault returns the module version or the provided default when it cannot be resolved.
func (m *Maven) GetVersionOrDefault(ctx context.Context, moduleDir *dagger.Directory, defaultVersion string) string {
	version, err := m.GetVersion(ctx, moduleDir)
	if err != nil {
		version = defaultVersion
	}
	return version
}

// readProject reads and unmarshals a pom.xml file into a lightweight pomProject representation.
func (m *Maven) readProject(ctx context.Context, pomFile *dagger.File) (*pomProject, error) {
	pomXML, err := pomFile.Contents(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to read pom.xml from directory: %w", err)
	}
	var project pomProject
	if err := xml.Unmarshal([]byte(pomXML), &project); err != nil {
		return nil, fmt.Errorf("failed to parse pom.xml: %w", err)
	}
	return &project, nil
}
