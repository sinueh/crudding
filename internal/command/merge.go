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
	start := bytes.Index(content, trimmed)
	return slices.Concat(content[:start], object.encode(jsonIndent(trimmed), 0), content[start+len(trimmed):]), nil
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
	result, err = editJSON(content, func(object *jsonObject, indent string) { changed = object.unmerge(values, indent, 0, "") })
	return result, changed, err
}

func (o *jsonObject) unmerge(values map[string]any, indent string, depth int, prefix string) (changed []string) {
	for _, key := range sortedKeys(values) {
		index := o.find(key)
		if index < 0 {
			continue
		}
		if nested, isObject := values[key].(map[string]any); isObject && len(nested) > 0 {
			child, err := parseObject(o.members[index].value)
			if err != nil {
				changed = append(changed, prefix+key)
				continue
			}
			changed = append(changed, child.unmerge(nested, indent, depth+1, prefix+key+".")...)
			if len(child.members) > 0 {
				o.members[index].value = child.encode(indent, depth+1)
				continue
			}
		} else if !sameJSON(o.members[index].value, values[key]) {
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
