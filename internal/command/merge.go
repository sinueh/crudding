package command

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"

	"github.com/sinueh/crudding/internal/manifest"
)

// Um merge só mexe nas chaves dele: o resto do arquivo continua byte a byte como
// estava, na mesma ordem, e o remove consegue desfazer.

// member é uma chave de um objeto JSON com o valor como está no arquivo.
type member struct {
	key   string
	value json.RawMessage
}

// jsonObject é um objeto JSON com as chaves na ordem do arquivo. inline diz se ele
// estava numa linha só.
type jsonObject struct {
	members []member
	inline  bool
}

func parseObject(raw []byte) (jsonObject, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	token, err := decoder.Token()
	if err != nil {
		return jsonObject{}, fmt.Errorf("decodificar JSON: %w", err)
	}
	if token != json.Delim('{') {
		return jsonObject{}, errors.New("o JSON não é um objeto")
	}
	var object jsonObject
	for decoder.More() {
		key, err := decoder.Token()
		if err != nil {
			return jsonObject{}, fmt.Errorf("decodificar JSON: %w", err)
		}
		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			return jsonObject{}, fmt.Errorf("decodificar JSON: %w", err)
		}
		object.members = append(object.members, member{key.(string), value})
	}
	if _, err := decoder.Token(); err != nil {
		return jsonObject{}, fmt.Errorf("decodificar JSON: %w", err)
	}
	if decoder.More() {
		return jsonObject{}, errors.New("decodificar JSON: há conteúdo depois do objeto")
	}
	object.inline = len(object.members) > 0 && !bytes.Contains(raw, []byte("\n"))
	return object, nil
}

func (o jsonObject) find(key string) int {
	return slices.IndexFunc(o.members, func(m member) bool { return m.key == key })
}

// add acrescenta key: no lugar dela, se as chaves estão em ordem alfabética (como
// o npm deixa as dependências), ou no fim.
func (o *jsonObject) add(key string, value json.RawMessage) {
	byKey := func(a, b member) int { return strings.Compare(a.key, b.key) }
	position := len(o.members)
	if len(o.members) > 1 && slices.IsSortedFunc(o.members, byKey) {
		position, _ = slices.BinarySearchFunc(o.members, member{key: key}, byKey)
	}
	o.members = slices.Insert(o.members, position, member{key, value})
}

// encode escreve o objeto, que está a depth níveis da raiz.
func (o jsonObject) encode(indent string, depth int) json.RawMessage {
	if len(o.members) == 0 {
		return json.RawMessage("{}")
	}
	separator, start, end := ", ", "", ""
	if !o.inline {
		start = "\n" + strings.Repeat(indent, depth+1)
		separator, end = ","+start, "\n"+strings.Repeat(indent, depth)
	}
	items := make([]string, len(o.members))
	for index, item := range o.members {
		items[index] = string(encodeJSON(item.key)) + ": " + string(item.value)
	}
	return json.RawMessage("{" + start + strings.Join(items, separator) + end + "}")
}

func encodeJSON(value any) []byte {
	var b bytes.Buffer
	encoder := json.NewEncoder(&b)
	encoder.SetEscapeHTML(false)
	_ = encoder.Encode(value) // value veio de um JSON
	return bytes.TrimSpace(b.Bytes())
}

// editJSON aplica edit no objeto da raiz de content, sem mexer no espaço em volta.
func editJSON(content []byte, edit func(object *jsonObject, indent string)) ([]byte, error) {
	trimmed := bytes.TrimSpace(content)
	object, err := parseObject(trimmed)
	if err != nil {
		return nil, err
	}
	edit(&object, jsonIndent(trimmed))
	encoded := []byte(object.encode(jsonIndent(trimmed), 0))
	if bytes.Contains(trimmed, []byte("\r\n")) { // as linhas novas também com \r\n
		encoded = bytes.ReplaceAll(bytes.ReplaceAll(encoded, []byte("\r\n"), []byte("\n")), []byte("\n"), []byte("\r\n"))
	}
	start := bytes.Index(content, trimmed)
	return slices.Concat(content[:start], encoded, content[start+len(trimmed):]), nil
}

// reindent troca a indentação from das linhas de value pela to: um valor de outro
// arquivo segue a indentação deste.
func reindent(value json.RawMessage, from, to string) json.RawMessage {
	if from == to || !bytes.Contains(value, []byte("\n")) {
		return value
	}
	lines := strings.Split(string(value), "\n")
	for index := 1; index < len(lines); index++ {
		rest, depth := lines[index], 0
		for strings.HasPrefix(rest, from) {
			rest, depth = rest[len(from):], depth+1
		}
		lines[index] = strings.Repeat(to, depth) + rest
	}
	return json.RawMessage(strings.Join(lines, "\n"))
}

// jsonIndent é a indentação usada no arquivo (dois espaços, se não der para saber).
func jsonIndent(content []byte) string {
	if _, rest, ok := bytes.Cut(content, []byte("\n")); ok {
		if indent := rest[:len(rest)-len(bytes.TrimLeft(rest, " \t"))]; len(indent) > 0 {
			return string(indent)
		}
	}
	return "  "
}

// mergeJSON mescla values em content: objetos são mesclados recursivamente e os
// demais valores, substituídos.
func mergeJSON(content []byte, values map[string]any) ([]byte, error) {
	return editJSON(content, func(object *jsonObject, indent string) { object.merge(values, indent, 0) })
}

func (o *jsonObject) merge(values map[string]any, indent string, depth int) {
	for _, key := range sortedKeys(values) {
		nested, isObject := values[key].(map[string]any)
		index := o.find(key)
		if !isObject {
			if value := encodeJSON(values[key]); index < 0 {
				o.add(key, value)
			} else if !sameJSON(o.members[index].value, values[key]) {
				o.members[index].value = value
			}
			continue
		}
		child := jsonObject{inline: o.inline}
		if index >= 0 {
			if existing, err := parseObject(o.members[index].value); err == nil {
				child = existing
			}
		}
		child.merge(nested, indent, depth+1)
		if value := child.encode(indent, depth+1); index < 0 {
			o.add(key, value)
		} else {
			o.members[index].value = value
		}
	}
}

// unmergeJSON tira de content os valores de values que continuam iguais, e os
// objetos que ficarem vazios. changed são os caminhos dos que mudaram.
func unmergeJSON(content []byte, values map[string]any) (result []byte, changed []string, err error) {
	result, err = editJSON(content, func(object *jsonObject, indent string) { changed = object.unmerge(values, indent, 0, "", false) })
	return result, changed, err
}

// ForceUnmergeJSON remove de content todas as chaves listadas em values, mesmo
// que o valor atual no arquivo tenha sido alterado pelo usuário. Usado apenas em
// cópias temporárias durante o crudding update --pack.
func ForceUnmergeJSON(content []byte, values map[string]any) ([]byte, error) {
	return editJSON(content, func(object *jsonObject, indent string) { object.unmerge(values, indent, 0, "", true) })
}

func (o *jsonObject) unmerge(values map[string]any, indent string, depth int, prefix string, force bool) (changed []string) {
	for _, key := range sortedKeys(values) {
		index := o.find(key)
		if index < 0 {
			continue
		}
		if nested, isObject := values[key].(map[string]any); isObject && len(nested) > 0 {
			child, err := parseObject(o.members[index].value)
			if err != nil {
				if !force {
					changed = append(changed, prefix+key)
					continue
				}
			} else {
				changed = append(changed, child.unmerge(nested, indent, depth+1, prefix+key+".", force)...)
				if len(child.members) > 0 {
					o.members[index].value = child.encode(indent, depth+1)
					continue
				}
			}
		} else if !force && !sameJSON(o.members[index].value, values[key]) {
			changed = append(changed, prefix+key)
			continue
		}
		o.members = slices.Delete(o.members, index, index+1)
	}
	return changed
}

func sameJSON(raw json.RawMessage, value any) bool {
	var current any
	return json.Unmarshal(raw, &current) == nil && reflect.DeepEqual(current, value)
}

// claimJSON separa, de values, o que este merge acrescenta a content (ou que outro
// comando já tinha acrescentado): é o que o remove pode tirar. Um valor igual que
// já era do usuário não entra. replaced diz se algum valor é trocado por outro.
func claimJSON(content map[string]any, values, owned map[string]any) (claimed map[string]any, replaced bool) {
	claimed = map[string]any{}
	for key, value := range values {
		current, exists := content[key]
		nested, isObject := value.(map[string]any)
		child, hasObject := current.(map[string]any)
		ownedValue, isOwned := owned[key]
		switch {
		case isObject && (hasObject || !exists) && len(nested) > 0:
			ownedChild, _ := ownedValue.(map[string]any)
			below, changed := claimJSON(child, nested, ownedChild)
			if replaced = replaced || changed; len(below) > 0 {
				claimed[key] = below
			}
		case !exists || isOwned && reflect.DeepEqual(current, value):
			claimed[key] = value
		case isObject && hasObject: // {} num objeto que já existe: nada a fazer
		case !reflect.DeepEqual(current, value):
			replaced = true
		}
	}
	return claimed, replaced
}

// ownedJSON junta os valores que as execuções acrescentaram ao JSON rel.
func ownedJSON(runs []manifest.Run, rel string) map[string]any {
	owned := map[string]any{}
	for _, run := range runs {
		for _, merge := range run.Merges {
			if merge.Path == rel {
				mergeValues(owned, merge.Value)
			}
		}
	}
	return owned
}

func mergeValues(target, values map[string]any) {
	for key, value := range values {
		nested, isObject := value.(map[string]any)
		if !isObject {
			target[key] = value
			continue
		}
		child, _ := target[key].(map[string]any)
		if child == nil {
			child = map[string]any{}
		}
		mergeValues(child, nested)
		target[key] = child
	}
}

// withoutJSON devolve values sem o que também está em other.
func withoutJSON(values, other map[string]any) map[string]any {
	rest := map[string]any{}
	for key, value := range values {
		kept, exists := other[key]
		nested, isObject := value.(map[string]any)
		if keptChild, ok := kept.(map[string]any); isObject && ok && len(nested) > 0 {
			if below := withoutJSON(nested, keptChild); len(below) > 0 {
				rest[key] = below
			}
		} else if !exists {
			rest[key] = value
		}
	}
	return rest
}

// JSONConflict é uma chave que os dois lados de um MergeJSON mudaram de jeitos
// diferentes. Ours e Theirs são o valor em cada lado; vazio se a chave saiu.
type JSONConflict struct {
	Path         string // as chaves, separadas por ponto
	Ours, Theirs string
}

// MergeJSON leva a ours o que mudou de base para theirs, os três objetos JSON,
// chave por chave: o que só um lado mudou fica, inclusive chaves novas dos dois
// lados (ex.: dependências), e objetos mudados nos dois são juntados por dentro.
// Uma chave que os dois mudaram de jeitos diferentes é um conflito, em que fica o
// valor de theirs. O formato de ours é mantido; sem mudanças, volta ours igual.
// base vazio é um arquivo criado dos dois lados. Um erro diz que algum dos três
// não é um objeto JSON (ex.: tem comentários).
func MergeJSON(base, ours, theirs []byte) (merged []byte, conflicts []JSONConflict, err error) {
	baseObject := jsonObject{}
	if len(bytes.TrimSpace(base)) > 0 {
		if baseObject, err = parseObject(bytes.TrimSpace(base)); err != nil {
			return nil, nil, err
		}
	}
	theirsObject, err := parseObject(bytes.TrimSpace(theirs))
	if err != nil {
		return nil, nil, err
	}
	changed, theirsIndent := false, jsonIndent(bytes.TrimSpace(theirs))
	merged, err = editJSON(ours, func(object *jsonObject, indent string) {
		changed, conflicts = object.merge3(baseObject, theirsObject, indentation{indent, theirsIndent}, 0, "")
	})
	if err != nil || !changed {
		return ours, conflicts, err
	}
	return merged, conflicts, nil
}

// indentation é a indentação de ours e a de theirs num MergeJSON.
type indentation struct{ ours, theirs string }

// merge3 é o MergeJSON de um objeto, que está a depth níveis da raiz. Diz se o
// objeto mudou.
func (o *jsonObject) merge3(base, theirs jsonObject, indent indentation, depth int, prefix string) (changed bool, conflicts []JSONConflict) {
	value := func(object jsonObject, key string) json.RawMessage {
		if index := object.find(key); index >= 0 {
			return object.members[index].value
		}
		return nil
	}
	keys := slices.Collect(func(yield func(string) bool) {
		for _, list := range [][]member{base.members, theirs.members} {
			for _, item := range list {
				if !yield(item.key) {
					return
				}
			}
		}
	})
	seen := map[string]bool{}
	for _, key := range keys {
		if seen[key] {
			continue
		}
		seen[key] = true
		before, mine, after := value(base, key), value(*o, key), value(theirs, key)
		switch {
		case equalRaw(before, after), equalRaw(mine, after):
			continue
		case equalRaw(before, mine):
			changed = true
			o.set(key, reindent(after, indent.theirs, indent.ours), theirs)
			continue
		}
		// Os dois mudaram: objetos são juntados por dentro.
		mineObject, mineErr := parseObject(mine)
		afterObject, afterErr := parseObject(after)
		beforeObject, beforeErr := parseObject(before)
		if before == nil {
			beforeObject, beforeErr = jsonObject{}, nil
		}
		if mineErr == nil && afterErr == nil && beforeErr == nil {
			below, inner := mineObject.merge3(beforeObject, afterObject, indent, depth+1, prefix+key+".")
			conflicts = append(conflicts, inner...)
			if below {
				changed = true
				o.set(key, mineObject.encode(indent.ours, depth+1), theirs)
			}
			continue
		}
		conflicts = append(conflicts, JSONConflict{prefix + key, string(mine), string(after)})
		changed = true
		o.set(key, reindent(after, indent.theirs, indent.ours), theirs)
	}
	return changed, conflicts
}

// set troca o valor de key; nil tira a chave. Uma chave nova vai para o lugar
// dela, se as chaves estão em ordem alfabética, ou para depois da que a precede
// em order.
func (o *jsonObject) set(key string, value json.RawMessage, order jsonObject) {
	index := o.find(key)
	switch {
	case value == nil && index >= 0:
		o.members = slices.Delete(o.members, index, index+1)
	case value == nil:
	case index >= 0:
		o.members[index].value = value
	case len(o.members) > 1 && slices.IsSortedFunc(o.members, func(a, b member) int { return strings.Compare(a.key, b.key) }):
		o.add(key, value)
	default:
		position := len(o.members)
		if at := order.find(key); at >= 0 {
			for previous := at - 1; previous >= 0; previous-- {
				if found := o.find(order.members[previous].key); found >= 0 {
					position = found + 1
					break
				}
				if previous == 0 {
					position = 0
				}
			}
			if at == 0 {
				position = 0
			}
		}
		o.members = slices.Insert(o.members, position, member{key, value})
	}
}

// equalRaw diz se a e b são o mesmo valor JSON (nil é a chave ausente).
func equalRaw(a, b json.RawMessage) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	var left, right any
	return json.Unmarshal(a, &left) == nil && json.Unmarshal(b, &right) == nil && reflect.DeepEqual(left, right)
}
