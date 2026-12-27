package test

import (
	"bytes"
	"strings"
	"testing"

	"github.com/sinueh/crudding/internal/project"
)

func TestReadName(t *testing.T) {
	name, err := project.ReadName(strings.NewReader("Minha API\n"), &bytes.Buffer{})
	if err != nil || name != "Minha API" {
		t.Fatalf("ReadName() = %q, %v", name, err)
	}
	for _, name := range []string{"", "../escape", "bad/name", "bad\\name", "a..b", "-x"} {
		if _, err := project.ReadName(strings.NewReader(name+"\n"), &bytes.Buffer{}); err == nil {
			t.Errorf("ReadName(%q) deveria falhar", name)
		}
	}
	if got := project.Slug("Minha API_2"); got != "minha-api-2" {
		t.Fatalf("Slug() = %q", got)
	}
}
