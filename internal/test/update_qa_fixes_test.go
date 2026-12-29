package test

import (
	"encoding/json"
	"strings"
	"testing"
)

// Se qualquer alvo do --all tem conflito, nada é gravado no disco (nem os alvos
// anteriores que não tinham conflito), e o --json mantém o formato {"updates": [...]}.
func TestUpdateAllAtomicOnPackConflict(t *testing.T) {
	_, _ = iacPackRepo(t)
	root := apiTemplateWithInfra(t)
	runOK(t, "add", "terraform", "lambda")

	// Só o pacote iac tem conflito; o template api-padrao não tem.
	writeFile(t, root, "infra/modules/lambda/main.tf",
		"resource \"aws_lambda_function\" \"pagamentos\" {\n  runtime = \"nodejs20.x\"\n  handler = \"index.handler\"\n}\n")
	before := readTree(t, root)

	code, stdout, stderr := runCLI("update", "--all", "--json")
	if code == 0 {
		t.Fatalf("esperado erro de conflito; stdout=%s", stdout)
	}
	if !strings.Contains(stderr, "nada foi gravado") {
		t.Errorf("stderr = %q", stderr)
	}
	assertSameTree(t, before, readTree(t, root))

	var resp struct {
		Command string `json:"command"`
		Error   string `json:"error"`
		Updates []struct {
			Template  string   `json:"template"`
			Pack      string   `json:"pack"`
			Created   []string `json:"created"`
			Modified  []string `json:"modified"`
			Removed   []string `json:"removed"`
			Conflicts []struct {
				Path string `json:"path"`
			} `json:"conflicts"`
		} `json:"updates"`
	}
	if err := json.Unmarshal([]byte(stdout), &resp); err != nil {
		t.Fatalf("stdout não é JSON: %v\n%s", err, stdout)
	}
	if resp.Command != "update" || resp.Error == "" || len(resp.Updates) != 2 {
		t.Fatalf("resp = %+v", resp)
	}
	if resp.Updates[0].Template != "api-padrao" || resp.Updates[1].Pack != "iac" || resp.Updates[1].Template != "" {
		t.Errorf("targets = %+v", resp.Updates)
	}
	if len(resp.Updates[1].Conflicts) != 1 || resp.Updates[1].Conflicts[0].Path != "infra/modules/lambda/main.tf" {
		t.Errorf("conflicts = %+v", resp.Updates[1].Conflicts)
	}
	for _, u := range resp.Updates {
		if len(u.Created) != 0 || len(u.Modified) != 0 || len(u.Removed) != 0 {
			t.Errorf("não gravou nada, mas reportou mudanças: %+v", u)
		}
	}
}

