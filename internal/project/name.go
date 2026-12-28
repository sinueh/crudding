// Package project valida e converte nomes de projeto.
package project

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
)

var namePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9 _.-]*[A-Za-z0-9_]$|^[A-Za-z0-9]$`)

func ValidateName(name string) error {
	if name == "" {
		return errors.New("nenhum nome de projeto informado")
	}
	if !namePattern.MatchString(name) || strings.Contains(name, "..") {
		return errors.New("nome inválido: use letras, números, espaços, hífens ou sublinhados; sem separadores de caminho")
	}
	return nil
}

// ReadName pergunta o nome do projeto.
func ReadName(input io.Reader, output io.Writer) (string, error) {
	fmt.Fprint(output, "Nome do projeto (nome da pasta): ")
	scanner := bufio.NewScanner(input)
	if !scanner.Scan() {
		if err := scanner.Err(); err != nil {
			return "", err
		}
		return "", errors.New("nenhum nome de projeto informado")
	}
	name := strings.TrimSpace(scanner.Text())
	return name, ValidateName(name)
}
