package manifest

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// O LockFile tem, para cada comando, a lista do que ele criou e mudou:
//
//	"handler product": [
//	  "internal/handlers/product.go",
//	  {"internal/routes/routes.go": "8 linhas 4a41fcc7"}
//	],
//	"crud product": [
//	  {"usa": ["model product", "handler product"]}
//	]
//
// Um texto é um arquivo criado. O código inserido não é copiado: fica só o código
// dele (patch.Mark). Um objeto no lugar do texto são os valores postos num JSON.
const (
	keptKind   = "mantido"
	mergedKind = "trocado"
	sharedKind = "compartilhado"
	eachKind   = "avulsa"
	usesKey    = "usa"
)

// Rows descreve o que run fez: cada item é um elemento da lista, em JSON. Uses sai
// num item para cada comando, para ser fácil juntar duas versões.
func (r Run) Rows() []string {
	var rows []string
	add := func(row string) {
		if !slices.Contains(rows, row) {
			rows = append(rows, row)
		}
	}
	detail := func(rel string, value any) { add("{" + jsonText(rel) + ": " + jsonText(value) + "}") }
	for _, rel := range r.Files {
		add(jsonText(rel))
	}
	for _, rel := range r.Kept {
		detail(rel, keptKind)
	}
	for _, shared := range r.Shared {
		if shared.Mark == "" {
			detail(shared.Path, sharedKind)
		} else {
			detail(shared.Path, sharedKind+" "+shared.Mark)
		}
	}
	for _, insert := range r.Inserts {
		switch {
		case insert.Each:
			detail(insert.Path, eachKind+" "+insert.Mark)
		case insert.Count == 1:
			detail(insert.Path, "1 linha "+insert.Mark)
		default:
			detail(insert.Path, fmt.Sprintf("%d linhas %s", insert.Count, insert.Mark))
		}
	}
	for _, merge := range r.Merges {
		detail(merge.Path, merge.Value)
	}
	for _, rel := range r.Merged {
		detail(rel, mergedKind)
	}
	for _, key := range r.Uses {
		add(usesRow(key))
	}
	return rows
}

func usesRow(keys ...string) string {
	quoted := make([]string, len(keys))
	for index, key := range keys {
		quoted[index] = jsonText(key)
	}
	return "{" + jsonText(usesKey) + ": [" + strings.Join(quoted, ", ") + "]}"
}

func jsonText(value any) string {
	var b bytes.Buffer
	encoder := json.NewEncoder(&b)
	encoder.SetEscapeHTML(false)
	_ = encoder.Encode(value) // texto ou o que veio de um JSON
	return strings.TrimSpace(b.String())
}

// SetRows troca o que run fez pelo que rows descreve (ver Rows).
func (r *Run) SetRows(rows []string) error {
	r.Files, r.Kept, r.Shared, r.Inserts, r.Merges, r.Merged, r.Uses = nil, nil, nil, nil, nil, nil, nil
	for _, row := range rows {
		if err := r.addRow([]byte(row)); err != nil {
			return err
		}
	}
	return nil
}

func (r *Run) addRow(row []byte) error {
	var rel string
	if json.Unmarshal(row, &rel) == nil {
		r.Files = append(r.Files, rel)
		return nil
	}
	var item map[string]any
	if err := json.Unmarshal(row, &item); err != nil || len(item) == 0 {
		return fmt.Errorf("%s não é conhecido", row)
	}
	for rel, value := range item {
		switch value := value.(type) {
		case []any:
			for _, used := range value {
				key, ok := used.(string)
				if !ok || rel != usesKey {
					return fmt.Errorf("%s não é conhecido", row)
				}
				if !slices.Contains(r.Uses, key) {
					r.Uses = append(r.Uses, key)
				}
			}
		case map[string]any:
			r.Merges = append(r.Merges, Merge{Path: rel, Value: value})
		case string:
			if !r.addDetail(rel, value) {
				return fmt.Errorf("%s não é conhecido", row)
			}
		default:
			return fmt.Errorf("%s não é conhecido", row)
		}
	}
	return nil
}

func (r *Run) addDetail(rel, detail string) bool {
	words := strings.Fields(detail)
	switch {
	case detail == keptKind:
		r.Kept = append(r.Kept, rel)
	case detail == mergedKind:
		r.Merged = append(r.Merged, rel)
	case detail == sharedKind:
		r.Shared = append(r.Shared, Shared{Path: rel})
	case len(words) == 2 && words[0] == sharedKind:
		r.Shared = append(r.Shared, Shared{rel, words[1]})
	case len(words) == 2 && words[0] == eachKind:
		r.Inserts = append(r.Inserts, Insert{Path: rel, Count: 1, Mark: words[1], Each: true})
	case len(words) == 3:
		count, err := strconv.Atoi(words[0])
		if err != nil || count < 1 {
			return false
		}
		r.Inserts = append(r.Inserts, Insert{Path: rel, Count: count, Mark: words[2]})
	default:
		return false
	}
	return true
}

// encodeLock escreve os registros, um item por linha; nil se não há nenhum. A ordem
// é sempre a mesma, com o que é de um nome (product) junto, para o git mostrar só o
// que mudou.
func encodeLock(runs []Run) []byte {
	if len(runs) == 0 {
		return nil
	}
	runs = slices.SortedStableFunc(slices.Values(runs), func(a, b Run) int {
		return cmp.Or(strings.Compare(a.Name, b.Name), strings.Compare(a.Command, b.Command))
	})
	commands := make([]string, len(runs))
	for index, run := range runs {
		rows := run.Rows()
		if len(run.Uses) > 0 {
			rows = append(rows[:len(rows)-len(run.Uses)], usesRow(run.Uses...))
		}
		list := "[]"
		if len(rows) > 0 {
			list = "[\n    " + strings.Join(rows, ",\n    ") + "\n  ]"
		}
		commands[index] = "  " + jsonText(run.Key()) + ": " + list
	}
	return []byte("{\n" + strings.Join(commands, ",\n") + "\n}\n")
}

// decodeLock lê os registros, pela chave.
func decodeLock(content []byte) (map[string]Run, error) {
	lists := map[string][]json.RawMessage{}
	var err error
	if hasConflict(content) {
		lists = conflictLists(content)
	} else if len(content) > 0 {
		err = json.Unmarshal(content, &lists)
	}
	lock := map[string]Run{}
	for key, rows := range lists {
		var run Run
		for _, row := range rows {
			err = errors.Join(err, run.addRow(row))
		}
		err = errors.Join(err, run.SetRows(run.Rows())) // sem repetidas
		run.Command, run.Name, _ = strings.Cut(key, " ")
		lock[key] = run
	}
	if err != nil {
		return nil, fmt.Errorf("%s inválido: %w; corrija-o ou apague o arquivo, que volta a ser feito pelas receitas", LockFile, err)
	}
	return lock, nil
}

func hasConflict(content []byte) bool {
	return slices.ContainsFunc(strings.Split(string(content), "\n"), func(line string) bool { return strings.HasPrefix(line, "<<<<<<< ") })
}

// conflictLists lê um arquivo com as marcas de conflito do git: valem as linhas dos
// dois lados, e sobra não atrapalha. Como as vírgulas e colchetes podem não fechar,
// lê linha a linha, como encodeLock as escreve.
func conflictLists(content []byte) map[string][]json.RawMessage {
	lists := map[string][]json.RawMessage{}
	key := ""
	for _, line := range linesWithoutDiff3Base(content) {
		line = strings.TrimSuffix(strings.TrimSpace(line), ",")
		name, opens := strings.CutSuffix(line, ": [")
		if !opens {
			name, opens = strings.CutSuffix(line, ": []")
		}
		if opens && json.Unmarshal([]byte(name), &key) == nil {
			lists[key] = append(lists[key], nil...)
		} else if key != "" && json.Valid([]byte(line)) {
			lists[key] = append(lists[key], json.RawMessage(line))
		}
	}
	return lists
}

// linesWithoutDiff3Base tira de content as marcas de conflito do git e o bloco
// base ("|||||||" até "=======") do modo diff3.
func linesWithoutDiff3Base(content []byte) []string {
	var kept []string
	inBase := false
	for _, line := range strings.Split(string(content), "\n") {
		switch {
		case strings.HasPrefix(line, "||||||| "):
			inBase = true
		case strings.HasPrefix(line, "======= "), line == "=======", strings.HasPrefix(line, ">>>>>>> "):
			inBase = false
		case !inBase && !strings.HasPrefix(line, "<<<<<<< "):
			kept = append(kept, line)
		}
	}
	return kept
}
