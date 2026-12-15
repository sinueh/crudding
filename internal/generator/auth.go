package generator

import (
	"fmt"
	"io/fs"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/sinueh/crudding/internal/generator/common"
	"github.com/sinueh/crudding/internal/manifest"
)

// SupportedAuthStrategies lista as estratégias de autenticação suportadas.
var SupportedAuthStrategies = []string{"jwt", "session", "api-key"}

// SupportedHashers lista os algoritmos de hash suportados.
var SupportedHashers = []string{"bcrypt", "argon2id"}

// ValidateAuthStrategy valida a estratégia informada.
func ValidateAuthStrategy(strategy string) error {
	if !slices.Contains(SupportedAuthStrategies, strategy) {
		return fmt.Errorf("estratégia de autenticação não suportada: %q (opções: %s)", strategy, strings.Join(SupportedAuthStrategies, ", "))
	}
	return nil
}

// ValidateHasher valida o algoritmo de hash informado.
func ValidateHasher(hasher string) error {
	if !slices.Contains(SupportedHashers, hasher) {
		return fmt.Errorf("algoritmo de hash não suportado: %q (opções: %s)", hasher, strings.Join(SupportedHashers, ", "))
	}
	return nil
}

// AuthOptions reúne as configurações para "crudding add auth".
type AuthOptions struct {
	Strategy   string
	Roles      []string
	Hasher     string
	HasRefresh bool
}

// AddAuth adiciona o módulo completo de autenticação ao projeto.
func AddAuth(root string, m manifest.Manifest, opts AuthOptions, templates fs.FS) (common.Result, error) {
	if m.HasAuth() {
		return common.Result{}, fmt.Errorf("o projeto já possui autenticação configurada (%s)", m.Auth.Strategy)
	}
	if m.Architecture == manifest.CustomArchitecture {
		return common.Result{}, fmt.Errorf("add auth não é suportado para projetos com arquitetura custom")
	}

	opts.Strategy = strings.ToLower(strings.TrimSpace(opts.Strategy))
	if opts.Strategy == "" {
		opts.Strategy = "jwt"
	}
	if opts.Strategy == "apikey" {
		opts.Strategy = "api-key"
	}
	if err := ValidateAuthStrategy(opts.Strategy); err != nil {
		return common.Result{}, err
	}

	opts.Hasher = strings.ToLower(strings.TrimSpace(opts.Hasher))
	if opts.Hasher == "" {
		opts.Hasher = "bcrypt"
	}
	if opts.Hasher == "argon2" {
		opts.Hasher = "argon2id"
	}
	if err := ValidateHasher(opts.Hasher); err != nil {
		return common.Result{}, err
	}

	if len(opts.Roles) == 0 {
		opts.Roles = []string{"admin", "user"}
	}

	templatesRoot, err := fs.Sub(templates, "templates")
	if err != nil {
		return common.Result{}, fmt.Errorf("acessar templates: %w", err)
	}

	config := m.Config()
	data := common.TemplateData(config)
	data["Strategy"] = opts.Strategy
	data["Roles"] = opts.Roles
	data["Hasher"] = opts.Hasher
	data["HasRefresh"] = opts.HasRefresh
	data["UserEntity"] = "users"

	data["AuthDir"] = AuthDir(m.Language, m.Architecture)
	switch m.Language {
	case "go":
		data["MiddlewareIdentifier"] = "RequireAuth"
		if mod := goModule(root); mod != "" {
			data["GoModule"] = mod
		}
	case "python":
		data["MiddlewareIdentifier"] = "get_current_user"
		data["AuthModule"] = strings.ReplaceAll(data["AuthDir"].(string), "/", ".")
		data["ConfigModule"] = pythonModule(m.Architecture, "config.config")
	case "node":
		data["MiddlewareIdentifier"] = "requireAuth"
		data["AuthDir"] = "src/auth"
	default:
		return common.Result{}, fmt.Errorf("add auth não é suportado para a linguagem %q", m.Language)
	}

	patch, err := buildAuthPatch(root, m, templatesRoot, data, opts)
	if err != nil {
		return common.Result{}, err
	}

	result, err := common.Apply(root, templatesRoot, patch)
	if err != nil {
		return common.Result{}, err
	}

	updated := m
	if onDisk, readErr := manifest.Read(filepath.Join(root, manifest.FileName)); readErr == nil {
		updated = onDisk
	}

	updated.SetAuth(manifest.AuthSpec{
		Strategy:             opts.Strategy,
		UserEntity:           "users",
		Roles:                opts.Roles,
		HasRefresh:           opts.HasRefresh,
		Hasher:               opts.Hasher,
		MiddlewareIdentifier: data["MiddlewareIdentifier"].(string),
	})

	if err := common.RecordCreated(&updated, result.Created); err != nil {
		return common.Result{}, err
	}
	if err := manifest.Write(root, updated); err != nil {
		return common.Result{}, err
	}

	return result, nil
}

// AuthDir é a pasta do módulo de autenticação gerado pelo add auth.
func AuthDir(language, architecture string) string {
	switch language {
	case "go":
		if architecture == "flat" {
			return "auth"
		}
		return "internal/auth"
	case "python":
		if architecture == "flat" {
			return "src/auth"
		}
		return "src/app/auth"
	default:
		return "src/auth"
	}
}

// pythonModule devolve o módulo Python de rel (ex.: "config.config") no
// pacote da arquitetura: src.<rel> no flat e src.app.<rel> nas demais.
func pythonModule(architecture, rel string) string {
	if architecture == "flat" {
		return "src." + rel
	}
	return "src.app." + rel
}

func buildAuthPatch(root string, m manifest.Manifest, templates fs.FS, data map[string]any, opts AuthOptions) (common.Patch, error) {
	languageRecipe := path.Join("langs", m.Language, "auth.crud.tmpl")
	if _, err := fs.Stat(templates, languageRecipe); err != nil {
		return common.Patch{}, fmt.Errorf("add auth não é suportado para a linguagem %q", m.Language)
	}

	patch := common.Patch{Data: data}
	for _, recipePath := range []string{"auth/auth.crud.tmpl", languageRecipe} {
		recipe, err := readDatabaseRecipe(templates, recipePath, data)
		if err != nil {
			return common.Patch{}, err
		}
		if err := recipe.addTo(&patch, root, m.Files, templates, data); err != nil {
			return common.Patch{}, fmt.Errorf("%s: %w", recipePath, err)
		}
	}

	// Migrações
	migrationDir := "auth/migrations/postgres"
	switch m.Database {
	case "mysql":
		migrationDir = "auth/migrations/mysql"
	case "mongo":
		migrationDir = "auth/migrations/mongo"
	}
	if _, err := fs.Stat(templates, migrationDir); err == nil {
		migFiles, err := migrationFiles(root, templates, migrationDir, "auth")
		if err != nil {
			return common.Patch{}, fmt.Errorf("migrationFiles %s: %w", migrationDir, err)
		}
		patch.Files = append(patch.Files, migFiles...)
	} else {
		return common.Patch{}, fmt.Errorf("fs.Stat %s: %w", migrationDir, err)
	}

	// Registro de rotas /auth nos arquivos do projeto
	if err := injectAuthRoutes(&patch, root, m, data); err != nil {
		return common.Patch{}, err
	}

	return patch, nil
}

func injectAuthRoutes(patch *common.Patch, root string, m manifest.Manifest, data map[string]any) error {
	authDir, _ := data["AuthDir"].(string)
	goMod, _ := data["GoModule"].(string)

	switch m.Language {
	case "go":
		routesFile := "internal/routes/routes.go"
		if m.Architecture == "flat" {
			routesFile = "routes.go"
		}
		if !exists(root, routesFile) {
			return nil
		}
		// Aliases evitam colisão com os pacotes do projeto (ex.: internal/handlers).
		importLines := fmt.Sprintf("\tauthhandlers \"%[1]s/%[2]s/handlers\"\n\tauthmiddlewares \"%[1]s/%[2]s/middlewares\"\n\tauthsecurity \"%[1]s/%[2]s/security\"\n", goMod, authDir)
		// O middleware precisa existir antes das rotas que o usam.
		setupLines := "\ttokenService := authsecurity.NewTokenService()\n" +
			"\tauthMiddleware := authmiddlewares.NewAuthMiddleware(tokenService)\n" +
			"\tauthHandler := authhandlers.NewAuthHandler(tokenService, authMiddleware, dbs...)\n"
		router := "api"
		switch m.Framework {
		case "chi":
			router = "r"
		case "raw":
			router = "mux"
		}
		registerLine := "\tauthHandler.RegisterRoutes(" + router + ")\n\n"

		return addRewrite(patch, root, routesFile, func(content []byte) ([]byte, error) {
			text := string(content)
			if strings.Contains(text, "authHandler") {
				return content, nil
			}
			idx := strings.Index(text, "import (\n")
			if idx == -1 {
				return nil, fmt.Errorf("%s: bloco import ( ... ) não encontrado", routesFile)
			}
			text = text[:idx+len("import (\n")] + importLines + text[idx+len("import (\n"):]

			setup := strings.Index(text, "func SetupRouter(")
			if setup == -1 {
				return nil, fmt.Errorf("%s: func SetupRouter não encontrada", routesFile)
			}
			// Logo depois da criação do roteador (r :=, app := ou mux :=).
			declared := strings.Index(text[setup:], " := ")
			if declared == -1 {
				return nil, fmt.Errorf("%s: criação do roteador não encontrada em SetupRouter", routesFile)
			}
			lineEnd := setup + declared + strings.Index(text[setup+declared:], "\n") + 1
			text = text[:lineEnd] + setupLines + text[lineEnd:]

			retPos := strings.LastIndex(text, "\treturn ")
			if retPos == -1 {
				return nil, fmt.Errorf("%s: return de SetupRouter não encontrado", routesFile)
			}
			text = text[:retPos] + registerLine + text[retPos:]
			return []byte(text), nil
		})

	case "python":
		mainFile := "src/app/main.py"
		if m.Architecture == "flat" {
			mainFile = "src/main.py"
		}
		if !exists(root, mainFile) {
			return nil
		}
		module := strings.ReplaceAll(authDir, "/", ".") + ".handlers.auth"
		var importLine, mountLine string
		switch m.Framework {
		case "fastapi":
			importLine = "from " + module + " import router as auth_router"
			mountLine = "app.include_router(auth_router)"
		case "flask":
			importLine = "from " + module + " import router as auth_router"
			mountLine = "app.register_blueprint(auth_router)"
		case "django":
			// Depois do django.setup(): as views importam django.http.
			importLine = "from " + module + " import urlpatterns as auth_urls"
			mountLine = `urlpatterns.append(path("auth/", include(auth_urls)))`
		default: // raw
			importLine = "from " + module + " import handle as handle_auth"
			mountLine = `ROUTES["auth"] = handle_auth`
		}

		return addRewrite(patch, root, mainFile, func(content []byte) ([]byte, error) {
			text := string(content)
			if strings.Contains(text, module) {
				return content, nil
			}
			main := strings.Index(text, `if __name__ == "__main__":`)
			if main == -1 {
				main = len(text)
			}
			if m.Framework == "django" {
				text = text[:main] + importLine + "\n" + mountLine + "\n\n" + text[main:]
			} else {
				text = importLine + "\n" + text[:main] + mountLine + "\n\n" + text[main:]
			}
			return []byte(text), nil
		})

	case "node":
		targetFile := "src/routes/index." + m.Runtime
		if !exists(root, targetFile) {
			targetFile = "src/main." + m.Runtime
		}
		if !exists(root, targetFile) {
			return nil
		}
		importLine := `import { authRouter } from "../auth/handlers/auth.js";`
		mountLine := `router.use("/auth", authRouter);`
		if strings.Contains(targetFile, "main") {
			importLine = `import { authRouter } from "./auth/handlers/auth.js";`
			mountLine = `app.use("/auth", authRouter);`
		}

		return addRewrite(patch, root, targetFile, func(content []byte) ([]byte, error) {
			text := string(content)
			if strings.Contains(text, "authRouter") {
				return content, nil
			}
			text = importLine + "\n" + text
			if retPos := strings.LastIndex(text, "export"); retPos != -1 {
				text = text[:retPos] + mountLine + "\n\n" + text[retPos:]
			} else {
				text += "\n" + mountLine + "\n"
			}
			return []byte(text), nil
		})
	}

	return nil
}
