// genall gera um projeto por combinação de linguagem, runtime, framework e
// arquitetura, para validar o catálogo embutido:
//
//	go run ./cmd/genall -out ./generated -lang go -- db postgres -- crud product name:str
package main

import (
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"

	"github.com/sinueh/crudding/internal/cli"
	"github.com/sinueh/crudding/internal/command"
)

func main() {
	log.SetFlags(0)
	out := flag.String("out", "generated", "pasta de saída; os projetos que já existirem nela dão erro")
	language := flag.String("lang", "", "só esta linguagem")
	flag.Parse()

	steps, err := cli.ParseSteps(flag.Args())
	if err != nil {
		log.Fatal(err)
	}
	if err := os.MkdirAll(*out, 0o755); err != nil {
		log.Fatal(err)
	}
	var catalog *command.Catalog
	if *language != "" {
		catalog, err = command.OpenCatalogFor("", *language)
	} else {
		catalog, err = command.OpenCatalog("")
	}
	if err != nil {
		log.Fatal(err)
	}
	defer catalog.Close()

	failed := false
	for _, config := range catalog.Combinations() {
		if *language != "" && config.Language != *language {
			continue
		}
		parts := []string{config.Language, config.Runtime, config.Framework, config.Architecture}
		config.Name = strings.ReplaceAll(strings.Join(parts, "-"), "--", "-")
		if _, err := command.New(filepath.Join(*out, config.Name), config, catalog, steps); err != nil {
			fmt.Printf("ERRO %s: %v\n", config.Name, err)
			failed = true
			continue
		}
		fmt.Println(config.Name)
	}
	if failed {
		os.Exit(1)
	}
}
