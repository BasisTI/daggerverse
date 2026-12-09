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
