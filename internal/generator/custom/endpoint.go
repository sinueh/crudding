package custom

import (
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/sinueh/crudding/internal/generator/common"
	"github.com/sinueh/crudding/internal/manifest"
	"github.com/sinueh/crudding/internal/project"
)

// reservedNames são palavras que não podem virar nome de endpoint, porque o
// nome vira pacote ou módulo na linguagem.
var reservedNames = map[string][]string{
	"python": {
		"and", "as", "assert", "async", "await", "break", "class", "continue", "def", "del", "elif", "else",
		"except", "finally", "for", "from", "global", "if", "import", "in", "is", "lambda",
		"nonlocal", "not", "or", "pass", "raise", "return", "try", "while", "with", "yield",
	},
	"go": {
		"break", "case", "chan", "const", "continue", "default", "defer", "else", "fallthrough", "for",
		"func", "go", "goto", "if", "import", "interface", "map", "package", "range", "return",
		"select", "struct", "switch", "type", "var",
	},
}

// CheckEndpoint valida o campo template_endpoint do manifesto sem olhar o disco, para a
// CLI falhar antes de pedir o nome do endpoint.
func CheckEndpoint(m manifest.Manifest) error {
	spec := m.TemplateEndpoint
	if err := project.ValidateEndpointName(spec.Name); err != nil {
		return fmt.Errorf("campo template_endpoint do %s: name: %w", manifest.FileName, err)
	}
	if len(spec.Files) == 0 {
		return fmt.Errorf("campo template_endpoint do %s: liste em files os arquivos do endpoint de exemplo %s", manifest.FileName, spec.Name)
	}
	return nil
}

// EndpointPatch monta o Patch de "crudding add endpoint name" a partir do
// campo template_endpoint de m: copia os arquivos do exemplo trocando o nome nos
// caminhos e no conteúdo e, em cada arquivo de register, duplica as linhas que
// mencionam o exemplo.
func EndpointPatch(root string, m manifest.Manifest, name string) (common.Patch, error) {
	return EndpointPatchWithOptions(root, m, name, false, nil)
}

// EndpointPatchWithOptions é o EndpointPatch que suporta proteger as rotas com autenticação e roles.
func EndpointPatchWithOptions(root string, m manifest.Manifest, name string, protected bool, roles []string) (common.Patch, error) {
	recipe, err := newEndpointRecipe(m, name)
	if err != nil {
		return common.Patch{}, err
	}
	files, err := recipe.outputs()
	if err != nil {
		return common.Patch{}, err
	}

	projectFS := os.DirFS(root)
	var patch common.Patch
	for _, file := range files {
		content, err := readRegular(projectFS, file.source)
		if err != nil {
			return common.Patch{}, fmt.Errorf("endpoint.files: %w", err)
		}
		if !isBinary(content) {
			content = []byte(recipe.rename.Replace(string(content)))
		}
		patch.Raw = append(patch.Raw, common.RawFile{OutputPath: file.output, Content: content})
	}
	for _, target := range recipe.spec.Register {
		if err := checkPaths(target, target); err != nil {
			return common.Patch{}, fmt.Errorf("endpoint.register: %w", err)
		}
		patch.Rewrites = append(patch.Rewrites, common.Rewrite{
			Path: target,
			Edit: func(content []byte) ([]byte, error) {
				return recipe.registerLinesWithOptions(root, m, target, name, content, protected, roles)
			},
		})
	}
	return patch, nil
}

// BackupRegister salva uma cópia limpa dos arquivos de register em
// .crudding/<template_endpoint.name>/ antes de remover o endpoint de exemplo da
// estrutura do projeto, para que futuros add/remove endpoint continuem
// funcionando.
func BackupRegister(root string, m *manifest.Manifest) error {
	recipe, err := buildEndpointRecipe(*m, m.TemplateEndpoint.Name, true)
	if err != nil {
		return err
	}
	files, err := recipe.outputs()
	if err != nil {
		return err
	}
	for _, file := range files {
		if file.output == file.source || strings.HasPrefix(file.output, ".crudding/") {
			return fmt.Errorf("%q é o endpoint de exemplo do campo template_endpoint do %s; os arquivos em %s não podem ser removidos", m.TemplateEndpoint.Name, manifest.FileName, file.source)
		}
	}
	var created []string
	for _, target := range recipe.spec.Register {
		if err := checkPaths(target, target); err != nil {
			return fmt.Errorf("endpoint.register: %w", err)
		}
		backupRel := path.Join(".crudding", recipe.spec.Name, target)
		backupPath := filepath.Join(root, filepath.FromSlash(backupRel))
		if _, err := os.Stat(backupPath); err == nil {
			continue
		}
		content, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(target)))
		if err != nil {
			return fmt.Errorf("ler %s: %w", target, err)
		}
		cleaned := stripOtherEndpoints(*m, recipe, content)
		if err := os.MkdirAll(filepath.Dir(backupPath), 0o755); err != nil {
			return fmt.Errorf("criar diretório para %s: %w", backupRel, err)
		}
		if err := os.WriteFile(backupPath, cleaned, 0o644); err != nil {
			return fmt.Errorf("gravar %s: %w", backupRel, err)
		}
		created = append(created, backupRel)
	}
	if len(created) > 0 {
		return common.RecordCreated(m, created)
	}
	return nil
}

func stripOtherEndpoints(m manifest.Manifest, sampleRecipe endpointRecipe, content []byte) []byte {
	lines := strings.Split(string(content), "\n")
	var sampleLines []string
	for _, line := range lines {
		if sampleRecipe.sampleLine(line) {
			sampleLines = append(sampleLines, line)
		}
	}
	if len(sampleLines) == 0 {
		return content
	}
	otherSet := map[string]bool{}
	for _, other := range m.Endpoints {
		if other == sampleRecipe.spec.Name {
			continue
		}
		otherRecipe, err := buildEndpointRecipe(m, other, true)
		if err != nil {
			continue
		}
		for _, line := range sampleLines {
			if trimmed := strings.TrimSpace(otherRecipe.rename.Replace(line)); trimmed != "" {
				otherSet[trimmed] = true
			}
		}
	}
	if len(otherSet) == 0 {
		return content
	}
	var kept []string
	for _, line := range lines {
		if otherSet[strings.TrimSpace(line)] {
			continue
		}
		kept = append(kept, line)
	}
	return []byte(strings.Join(kept, "\n"))
}

// EndpointRemovalPlan monta o RemovalPlan de "crudding remove endpoint name":
// os arquivos copiados do exemplo, as pastas criadas para eles (removidas se
// ficarem vazias) e as linhas duplicadas nos arquivos de register.
func EndpointRemovalPlan(root string, m manifest.Manifest, name string) (common.RemovalPlan, error) {
	recipe, err := buildEndpointRecipe(m, name, true)
	if err != nil {
		return common.RemovalPlan{}, err
	}
	files, err := recipe.outputs()
	if err != nil {
		return common.RemovalPlan{}, err
	}

	var plan common.RemovalPlan
	for _, file := range files {
		if file.output == file.source || strings.HasPrefix(file.output, ".crudding/") {
			return common.RemovalPlan{}, fmt.Errorf("%q é o endpoint de exemplo do campo template_endpoint do %s; os arquivos em %s não podem ser removidos", name, manifest.FileName, file.source)
		}
		plan.Files = append(plan.Files, file.output)
		// Só as pastas cujo caminho contém o nome do endpoint (ex.: internal/invoice ou internal/template).
		for source, output := path.Dir(file.target), path.Dir(file.output); source != "." && recipe.rename.mentions(source); source, output = path.Dir(source), path.Dir(output) {
			if !slices.Contains(plan.Directories, output) {
				plan.Directories = append(plan.Directories, output)
			}
		}
	}
	for _, target := range recipe.spec.Register {
		if err := checkPaths(target, target); err != nil {
			return common.RemovalPlan{}, fmt.Errorf("endpoint.register: %w", err)
		}
		content, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(target)))
		if err != nil {
			return common.RemovalPlan{}, fmt.Errorf("ler %s: %w", target, err)
		}
		var lines []string
		for _, line := range strings.Split(string(content), "\n") {
			if recipe.sampleLine(line) {
				lines = append(lines, recipe.rename.Replace(line))
			}
		}
		if len(lines) == 0 {
			backupPath := filepath.Join(root, filepath.FromSlash(path.Join(".crudding", recipe.spec.Name, target)))
			if refContent, err := os.ReadFile(backupPath); err == nil {
				for _, line := range strings.Split(string(refContent), "\n") {
					if recipe.sampleLine(line) {
						lines = append(lines, recipe.rename.Replace(line))
					}
				}
			}
		}
		if len(lines) > 0 {
			plan.Removals = append(plan.Removals, common.LineRemoval{Path: target, Lines: lines})
		}
	}
	return plan, nil
}

// endpointRecipe é o campo endpoint validado, com a troca exemplo -> nome novo.
type endpointRecipe struct {
	spec   manifest.EndpointSpec
	rename nameReplacer
	// others são formas de outros endpoints que contêm o nome do exemplo (ex.:
	// user_profile quando o exemplo é user): linhas com elas não são do exemplo.
	others []string
}

type endpointFile struct{ source, target, output string }

func newEndpointRecipe(m manifest.Manifest, name string) (endpointRecipe, error) {
	return buildEndpointRecipe(m, name, false)
}

func buildEndpointRecipe(m manifest.Manifest, name string, allowSample bool) (endpointRecipe, error) {
	if err := CheckEndpoint(m); err != nil {
		return endpointRecipe{}, err
	}
	if err := project.ValidateEndpointName(name); err != nil {
		return endpointRecipe{}, err
	}
	if slices.Contains(reservedNames[m.Language], name) {
		return endpointRecipe{}, fmt.Errorf("%q é uma palavra reservada em %s", name, m.Language)
	}
	spec := m.TemplateEndpoint
	if !allowSample && name == spec.Name {
		return endpointRecipe{}, fmt.Errorf("%q é o endpoint de exemplo do campo template_endpoint do %s; use outro nome", name, manifest.FileName)
	}

	from, to := endpointForms(spec.Name), endpointForms(name)
	pairs := make([][2]string, len(from))
	for index := range from {
		pairs[index] = [2]string{from[index], to[index]}
	}
	// Num exemplo de uma palavra só, snake_case e camelCase coincidem (user).
	// Seguido de maiúscula (userRepo, userID), é camelCase: vira orderItemRepo.
	if camel := from[len(from)-1]; camel == from[0] {
		for letter := 'A'; letter <= 'Z'; letter++ {
			pairs = append(pairs, [2]string{camel + string(letter), to[len(to)-1] + string(letter)})
		}
	}
	recipe := endpointRecipe{spec: spec, rename: newNameReplacer(pairs)}
	for _, other := range m.Endpoints {
		if other == spec.Name {
			continue
		}
		for _, form := range endpointForms(other) {
			if recipe.rename.mentions(form) && !slices.Contains(recipe.others, form) {
				recipe.others = append(recipe.others, form)
			}
		}
	}
	return recipe, nil
}

// outputs liga cada arquivo do exemplo ao caminho do arquivo novo.
func (r endpointRecipe) outputs() ([]endpointFile, error) {
	files := make([]endpointFile, len(r.spec.Files))
	prefix := ".crudding/" + r.spec.Name + "/"
	for index, source := range r.spec.Files {
		var target string
		switch {
		case strings.HasPrefix(source, prefix):
			target = strings.TrimPrefix(source, prefix)
			if !r.rename.mentions(target) {
				target = path.Join(path.Dir(target), r.spec.Name, path.Base(target))
			}
		case strings.HasPrefix(source, ".crudding/"):
			target = strings.TrimPrefix(source, ".crudding/")
		default:
			target = source
		}
		output := r.rename.Replace(target)
		if err := checkPaths(source, output); err != nil {
			return nil, fmt.Errorf("endpoint.files: %w", err)
		}
		if !r.rename.mentions(target) {
			return nil, fmt.Errorf("endpoint.files: %s não contém o nome do exemplo %q, então o arquivo novo teria o mesmo caminho", source, r.spec.Name)
		}
		files[index] = endpointFile{source: source, target: target, output: output}
	}
	return files, nil
}

// sampleLine diz se a linha é do endpoint de exemplo: menciona o exemplo e não
// menciona outro endpoint cujo nome contém o dele.
func (r endpointRecipe) sampleLine(line string) bool {
	return r.rename.mentions(line) && !slices.ContainsFunc(r.others, func(form string) bool { return strings.Contains(line, form) })
}

func (r endpointRecipe) registerLinesWithOptions(root string, m manifest.Manifest, target, name string, content []byte, protected bool, roles []string) ([]byte, error) {
	updated, err := r.registerLines(root, m, target, name, content)
	if err != nil {
		return nil, err
	}
	return protectRegisteredContent(updated, m, name, protected, roles), nil
}

// protectRegisteredContent ajusta as linhas de registro do endpoint name: tira
// a proteção que veio da linha copiada (de outro endpoint) e aplica a pedida
// (--protected/--roles/--owner), no formato do framework.
func protectRegisteredContent(content []byte, m manifest.Manifest, name string, protected bool, roles []string) []byte {
	switch m.Language {
	case "go":
		return []byte(protectGoRoutes(string(content), m.Framework, name, protected, roles))
	case "python":
		return protectPythonRoutes(content, m, name, protected, roles)
	case "node":
		return protectNodeRoutes(content, name, protected, roles)
	}
	return content
}

func quotedRoles(roles []string) string {
	quoted := make([]string, len(roles))
	for index, role := range roles {
		quoted[index] = strconv.Quote(role)
	}
	return strings.Join(quoted, ", ")
}

var (
	goMiddlewareArg = regexp.MustCompile(`authMiddleware\.Require\w+\([^()]*\),\s*`)
	goChiWith       = regexp.MustCompile(`\.With\((?:[^()]|\([^()]*\))*authMiddleware(?:[^()]|\([^()]*\))*\)\.`)
	goRawProtected  = regexp.MustCompile(`^(\s*)(\w+)\.Handle\(("[^"]*"),\s*.*http\.HandlerFunc\(([\w.]+)\)\)+\s*$`)
	goRouteMethod   = regexp.MustCompile(`\b(\w+)\.(Get|Post|Put|Patch|Delete)\(`)
	goRawRoute      = regexp.MustCompile(`^(\s*)(\w+)\.HandleFunc\(("[^"]*"),\s*([\w.]+)\)\s*$`)
)

// protectGoRoutes protege as rotas do handler <camelCase>Handler: gin e fiber
// recebem os middlewares antes do handler, chi usa With(...) e net/http embrulha
// o handler.
func protectGoRoutes(text, framework, name string, protected bool, roles []string) string {
	forms := endpointForms(name)
	handler := regexp.MustCompile(`\b` + regexp.QuoteMeta(forms[len(forms)-1]) + `Handler\.(Create|List|GetByID|Update|Delete)\b`)
	protected = protected || len(roles) > 0
	lines := strings.Split(text, "\n")
	for index, line := range lines {
		if !handler.MatchString(line) {
			continue
		}
		switch framework {
		case "chi":
			line = goChiWith.ReplaceAllString(line, ".")
			if protected {
				middlewares := "authMiddleware.RequireAuth"
				if len(roles) > 0 {
					middlewares += ", authMiddleware.RequireRoles(" + quotedRoles(roles) + ")"
				}
				if loc := goRouteMethod.FindStringSubmatchIndex(line); loc != nil {
					line = line[:loc[3]] + ".With(" + middlewares + ")" + line[loc[3]:]
				}
			}
		case "raw":
			line = goRawProtected.ReplaceAllString(line, "${1}${2}.HandleFunc(${3}, ${4})")
			if protected {
				if match := goRawRoute.FindStringSubmatch(line); match != nil {
					inner := "http.HandlerFunc(" + match[4] + ")"
					if len(roles) > 0 {
						inner = "authMiddleware.RequireRoles(" + quotedRoles(roles) + ")(" + inner + ")"
					}
					line = match[1] + match[2] + ".Handle(" + match[3] + ", authMiddleware.RequireAuth(" + inner + "))"
				}
			}
		default: // gin e fiber
			line = goMiddlewareArg.ReplaceAllString(line, "")
			if protected {
				middlewares := "authMiddleware.RequireAuth(), "
				if len(roles) > 0 {
					middlewares += "authMiddleware.RequireRoles(" + quotedRoles(roles) + "), "
				}
				loc := handler.FindStringIndex(line)
				line = line[:loc[0]] + middlewares + line[loc[0]:]
			}
		}
		lines[index] = line
	}
	return strings.Join(lines, "\n")
}

var (
	pyFastAPIDependencies = regexp.MustCompile(`,\s*dependencies=\[.*\]\)\s*$`)
	pyProtectCall         = regexp.MustCompile(`protect\((\w+)(?:,\s*roles=\[[^\]]*\])?\)`)
)

// protectPythonRoutes protege o registro do endpoint em main.py: FastAPI usa
// dependencies=[...] no include_router; Flask, Django e o servidor raw
// embrulham o blueprint, as urlpatterns ou o handler com protect(...).
func protectPythonRoutes(content []byte, m manifest.Manifest, name string, protected bool, roles []string) []byte {
	protected = protected || len(roles) > 0
	var target *regexp.Regexp
	switch m.Framework {
	case "fastapi":
		target = regexp.MustCompile(`\binclude_router\(` + name + `_router\b`)
	case "flask":
		target = regexp.MustCompile(`\bregister_blueprint\((?:protect\()?` + name + `_router\b`)
	case "django":
		target = regexp.MustCompile(`\binclude\((?:protect\()?` + name + `_urls\b`)
	default:
		target = regexp.MustCompile(`:\s*(?:protect\()?handle_` + name + `\b`)
	}
	lines := strings.Split(string(content), "\n")
	for index, line := range lines {
		if !target.MatchString(line) {
			continue
		}
		if m.Framework == "fastapi" {
			line = pyFastAPIDependencies.ReplaceAllString(line, ")")
			if len(roles) > 0 {
				line = strings.TrimSuffix(line, ")") + ", dependencies=[Depends(get_current_user), Depends(require_roles([" + quotedRoles(roles) + "]))])"
			} else if protected {
				line = strings.TrimSuffix(line, ")") + ", dependencies=[Depends(get_current_user)])"
			}
		} else {
			line = pyProtectCall.ReplaceAllString(line, "$1")
			if protected {
				variable := name + "_router"
				switch m.Framework {
				case "django":
					variable = name + "_urls"
				case "raw":
					variable = "handle_" + name
				}
				call := "protect(" + variable + ")"
				if len(roles) > 0 {
					call = "protect(" + variable + ", roles=[" + quotedRoles(roles) + "])"
				}
				line = regexp.MustCompile(`\b`+variable+`\b`).ReplaceAllString(line, call)
			}
		}
		lines[index] = line
	}
	text := strings.Join(lines, "\n")
	if !protected {
		return []byte(text)
	}

	authModule := "src.app.auth"
	if m.Architecture == "flat" {
		authModule = "src.auth"
	}
	importLine := "from " + authModule + ".middlewares.auth import protect"
	if m.Framework == "fastapi" {
		importLine = "from fastapi import Depends\nfrom " + authModule + ".middlewares.auth import get_current_user, require_roles"
	}
	if strings.Contains(text, authModule+".middlewares.auth import") {
		return []byte(text)
	}
	if m.Framework == "django" {
		// Depois do django.setup(): o middleware importa django.urls.
		if idx := strings.Index(text, "django.setup()\n"); idx != -1 {
			idx += len("django.setup()\n")
			return []byte(text[:idx] + "\n" + importLine + "\n" + text[idx:])
		}
	}
	return []byte(importLine + "\n" + text)
}

func protectNodeRoutes(content []byte, name string, protected bool, roles []string) []byte {
	if !protected && len(roles) == 0 {
		return content
	}
	lines := strings.Split(string(content), "\n")
	roleArgs := `"` + strings.Join(roles, `", "`) + `"`
	for i, line := range lines {
		if strings.Contains(line, `"/`+name+`"`) && strings.Contains(line, "use(") {
			if len(roles) > 0 {
				lines[i] = strings.Replace(line, name+"Router", fmt.Sprintf("requireAuth, requireRoles([%s]), %sRouter", roleArgs, name), 1)
			} else if protected {
				lines[i] = strings.Replace(line, name+"Router", fmt.Sprintf("requireAuth, %sRouter", name), 1)
			}
		}
	}
	return []byte(strings.Join(lines, "\n"))
}

// registerLines registra o novo endpoint em target: usa as linhas do exemplo
// se ainda estiverem em content; caso o exemplo tenha sido removido da
// estrutura do projeto, usa outro endpoint ativo ou o backup em .crudding/.
func (r endpointRecipe) registerLines(root string, m manifest.Manifest, target, name string, content []byte) ([]byte, error) {
	if slices.ContainsFunc(strings.Split(string(content), "\n"), r.sampleLine) {
		return r.duplicateLines(target, content)
	}
	for i := len(m.Endpoints) - 1; i >= 0; i-- {
		anchor := m.Endpoints[i]
		if anchor == r.spec.Name {
			continue
		}
		anchorManifest := m
		anchorManifest.TemplateEndpoint.Name = anchor
		anchorRecipe, err := buildEndpointRecipe(anchorManifest, name, false)
		if err == nil && slices.ContainsFunc(strings.Split(string(content), "\n"), anchorRecipe.sampleLine) {
			return anchorRecipe.duplicateLines(target, content)
		}
	}
	backupPath := filepath.Join(root, filepath.FromSlash(path.Join(".crudding", r.spec.Name, target)))
	refContent, err := os.ReadFile(backupPath)
	if err != nil {
		return r.duplicateLines(target, content)
	}
	return r.insertFromReference(target, refContent, content)
}

func (r endpointRecipe) insertFromReference(target string, refContent, content []byte) ([]byte, error) {
	refLines := strings.Split(string(refContent), "\n")
	curLines := strings.Split(string(content), "\n")
	var result []string
	curIdx := 0
	found := false
	for refIdx := 0; refIdx < len(refLines); refIdx++ {
		if r.sampleLine(refLines[refIdx]) {
			found = true
			result = append(result, r.rename.Replace(refLines[refIdx]))
			continue
		}
		matchIdx := -1
		for i := curIdx; i < len(curLines); i++ {
			if curLines[i] == refLines[refIdx] {
				matchIdx = i
				break
			}
		}
		if matchIdx >= 0 {
			result = append(result, curLines[curIdx:matchIdx+1]...)
			curIdx = matchIdx + 1
		}
	}
	result = append(result, curLines[curIdx:]...)
	if !found {
		return nil, fmt.Errorf("endpoint.register: %s não tem nenhuma linha que mencione o endpoint de exemplo %q", target, r.spec.Name)
	}
	return []byte(strings.Join(result, "\n")), nil
}

// duplicateLines repete cada bloco de linhas consecutivas do exemplo logo
// depois dele, com o nome novo.
func (r endpointRecipe) duplicateLines(target string, content []byte) ([]byte, error) {
	lines := strings.Split(string(content), "\n")
	result := make([]string, 0, len(lines))
	found := false
	for start := 0; start < len(lines); {
		end := start
		for end < len(lines) && r.sampleLine(lines[end]) {
			end++
		}
		if end == start {
			result = append(result, lines[start])
			start++
			continue
		}
		found = true
		result = append(result, lines[start:end]...)
		for _, line := range lines[start:end] {
			result = append(result, r.rename.Replace(line))
		}
		start = end
	}
	if !found {
		return nil, fmt.Errorf("endpoint.register: %s não tem nenhuma linha que mencione o endpoint de exemplo %q", target, r.spec.Name)
	}
	return []byte(strings.Join(result, "\n")), nil
}

// endpointForms devolve as formas de um nome snake_case usadas no código:
// snake_case, kebab-case, PascalCase e camelCase.
func endpointForms(name string) []string {
	var pascal strings.Builder
	for _, part := range strings.Split(name, "_") {
		if part != "" {
			pascal.WriteString(strings.ToUpper(part[:1]) + part[1:])
		}
	}
	forms := []string{name, strings.ReplaceAll(name, "_", "-"), pascal.String()}
	if p := pascal.String(); p != "" {
		forms = append(forms, strings.ToLower(p[:1])+p[1:])
	}
	return forms
}

func readRegular(fsys fs.FS, name string) ([]byte, error) {
	info, err := fs.Lstat(fsys, name)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s não é um arquivo comum", name)
	}
	return fs.ReadFile(fsys, name)
}

// EndpointRenamer devolve a troca de nomes que o "add endpoint name" aplica
// aos arquivos copiados do exemplo (snake, kebab, Pascal e camelCase), para
// quem gera o conteúdo do endpoint por outro caminho (ex.: campos tipados)
// produzir os mesmos identificadores das linhas de register.
func EndpointRenamer(m manifest.Manifest, name string) (func(string) string, error) {
	recipe, err := newEndpointRecipe(m, name)
	if err != nil {
		return nil, err
	}
	return recipe.rename.Replace, nil
}
