package manifest

import (
	"encoding/json"
	"fmt"
	"os"
)

// V1 é o que ainda interessa de um project.crud da versão 1, para convertê-lo.
type V1 struct {
	Name         string   `json:"name"`
	Language     string   `json:"language"`
	Runtime      string   `json:"runtime"`
	Framework    string   `json:"framework"`
	Architecture string   `json:"architecture"`
	Endpoints    []string `json:"endpoints"`
	// TemplateEndpoint é o endpoint de exemplo que "add endpoint" copiava.
	TemplateEndpoint V1Endpoint      `json:"template_endpoint"`
	LegacyEndpoint   V1Endpoint      `json:"endpoint"` // nome anterior do campo
	Database         string          `json:"database"`
	Databases        []string        `json:"databases"`
	Auth             json.RawMessage `json:"auth"`
	Ignore           []string        `json:"ignore"`
	Commands         []struct {
		Command string            `json:"command"`
		Name    string            `json:"name"`
		Args    map[string]string `json:"args"`
		Files   []string          `json:"files"`
		Inserts []Lines           `json:"inserts"`
		Edited  []string          `json:"edited"`
	} `json:"commands"`
}

type V1Endpoint struct {
	Name     string   `json:"name"`
	Files    []string `json:"files"`
	Register []string `json:"register"`
}

// ReadV1 lê um project.crud da versão 1.
func ReadV1(path string) (V1, error) {
	content, err := os.ReadFile(path)
	if err != nil {
		return V1{}, fmt.Errorf("ler %s: %w", path, err)
	}
	var old V1
	if err := json.Unmarshal(content, &old); err != nil {
		return V1{}, fmt.Errorf("%s inválido: %w", path, err)
	}
	if old.TemplateEndpoint.Name == "" {
		old.TemplateEndpoint = old.LegacyEndpoint
	}
	return old, nil
}
