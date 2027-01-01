# crudding

CLI written in Go 1.27 that builds APIs out of small commands. Each command adds one specific piece of code to the project (a model, a repository, a database, login) and can be undone; bigger commands are just combinations of smaller ones. Like Lego.

![App Screenshot](docs/assets/panel.svg)

## Install

```sh
go install github.com/sinueh/crudding/cmd/crudding@latest
```

Or, from source, `make install`.

## Quick start

```sh
crudding new n:shop l:go f:gin a:layered -- db postgres -- auth -- crud product name:str price:decimal
cd shop
crudding add crud review text:text product:ref author:owner
crudding remove crud review
```

Run `crudding` with no arguments for an interactive menu.

## The pieces

| Command | Adds |
| :--- | :--- |
| `base` | the skeleton: HTTP server, config and the `{{slot "..."}}` templates where other commands plug in. `crudding new` runs it |
| `db <postgres\|mysql\|mongo>` | connection, migration runner and (through `compose`) the database container |
| `compose <engine>` | only the `docker-compose.yml` service and its `.env.example` variables |
| `auth [--refresh]` | sign up, JWT login and route protection; `auth-migration` creates its tables |
| `model <name> <field:type>...` | entity plus request and response bodies, with validation |
| `migration <name>` | SQL migration for the model's table |
| `repository <name>` | data access: SQL with postgres/mysql, in memory otherwise |
| `service <name>` | business rules, on top of the repository |
| `handler <name> [--protected] [roles:a,b] [read:public]` | HTTP routes, registered in the server. `read:public` keeps GET open and protects only writes |
| `test <name>` | tests for those routes. In Go and Node it also brings the helpers your own tests can use: `test-base`, `test-auth` and `test-db` |
| `crud <name> <field:type>...` | all of the model pieces above, in order |

Use `crud` for a full CRUD, or only the pieces you want:

```sh
crudding add model invoice total:decimal     # just the model
crudding add repository invoice              # later: data access for it
```

`repository`, `service`, `handler` and `test` read the fields from the model, so you only type them once. A piece that needs another one says which command to run first.

Run `crudding commands` to list what the current project can use and `crudding add <command> --help` for the arguments.

### Stacks

| Language | Frameworks | Commands |
| :--- | :--- | :--- |
| Go | `raw` (net/http), `gin`, `fiber`, `chi` | all |
| Python | `raw` (http.server), `fastapi`, `django`, `flask` | all; `db` accepts `orm:sqlalchemy` |
| Node (TypeScript) | `raw` (node:http), `express`, `fastify`, `nest` | all |

Architectures, in every language: `flat`, `layered`, `modular`, `hexagonal`, `clean_arch`. `crudding stacks` prints this list.

### Fields

`name:type`, with a trailing `?` for optional and, if you need them, `:min=0` and `:unique` (`stock:int:min=0`, `sku:str:unique`). Types: `str`, `text`, `int`, `float`, `decimal`, `bool`, `date`, `datetime`, `uuid`, `ref` (`category:ref` is the column `category_id`, a foreign key to `category`) and `owner` (`author:owner` stores the logged-in user in `author_id`, and each one only sees their own records). Details in [fields.md](.agents/skills/crudding/references/fields.md).

## Batches, undo and `project.crud`

```sh
crudding add crud category name:str -- crud product name:str category:ref
```

Commands separated by `--` run in order, all or nothing: if one fails, the project is left untouched. Existing files are never overwritten.

`project.crud`, at the project root, lists the commands you ran, exactly as you typed them. `.crudding/lock.json` lists, for each command, the files it created and where its slots/merges landed, without a copy of the code: commit it with the project. `crudding remove` undoes what a command added and re-renders slotted files cleanly without leaving comment markers behind. It refuses to remove something another command still needs, leaves JSON values you have edited (with a warning) and keeps migrations, since they may already have been applied. If the lock is lost, it is rebuilt from the recipes.

`project.crud` also has `layout`: where each kind of file goes. Edit it to match your own folders:

```json
"layout": { "model": "internal/models/{{.name}}.go", "handler": "internal/handlers/{{.name}}.go" }
```

To use crudding in a project it did not create, run `crudding init l:go f:gin a:layered`, adjust `layout` and define `.crudding/commands/` templates with `{{slot "..."}}` (or generate recipes from existing examples via `crudding commands create ... --register`).

## Your own commands

A command is a recipe, `<command>.crud`, plus a folder with its templates. The official commands are written in this exact same format (see [`commands/`](commands)) and live in self-contained per-language remote git repositories (`https://github.com/crudding/crudding-web-go.git`, `crudding-web-python.git`, `crudding-web-node.git`), downloaded on demand into `~/.crudding/commands/` for the language you use. Anything they do, yours can do too:

```json
{
  "summary": "queue worker",
  "args": [{ "name": "name", "type": "name" }, { "name": "queue", "default": "default" }],
  "requires": ["base"],
  "files": [{ "from": "worker.go.tmpl", "to": "internal/workers/{{.name}}.go" }],
  "slots": { "workers": { "lines": ["go workers.Start{{.name.Pascal}}(\"{{.queue}}\")"] } },
  "next": ["go mod tidy"]
}
```

Here `{{slot "workers"}}` is a slot of your own: copy `base` (`crudding commands copy base`) and put `{{slot "workers"}}` in `.crudding/commands/base/main.go.tmpl`, where the calls should go — no marker comments appear in the generated `main.go`.

Commands are looked up in this order:

1. `.crudding/commands/` in the project, versioned with it;
2. `~/.crudding/commands/<pack>/`, available to all your projects;
3. `~/.crudding/commands/crudding-<lang>/` (self-contained per-language official pack, with `stack.json` and all recipes at its root), pulled on demand.

Stacks (`stack.json` at a single-language pack root, or `<lang>/stack.json`) are loaded dynamically in the same priority order, so a command pack can also add new languages or override existing stacks. A recipe with the same name replaces lower-priority ones, even inside `crud`. To change how services are generated in a project, copy that piece and edit it:

```sh
crudding commands copy service      # → .crudding/commands/service.crud and service/
```

If what you want is "another one like this", write the first one by hand and turn it into a command. Copies get the new name in every form (`sample_job`, `SampleJob`, `sampleJob`, `sample-job`), and the lines about it in the shared files are repeated:

```sh
crudding commands create job sample_job src/jobs/sample_job.py tests/test_sample_job.py --register src/jobs/__init__.py
crudding add job send_email
```

Share commands through git:

```sh
crudding commands pull https://github.com/acme/crudding-commands.git acme   # [--ref tag] [--path folder]
crudding commands update acme
crudding commands update                                                    # updates official packs (installed or current project's language)
```

To customize the official repositories or use a local directory (for development or offline use), set `CRUDDING_COMMANDS_REPO_BASE` (prefix such as `https://github.com/myorg/crudding`, or `off` to disable auto-pull), `CRUDDING_COMMANDS_REPOS` (JSON map of language/pack to URL or `{"url","ref","path"}`), `CRUDDING_COMMANDS_REF`, or `CRUDDING_DEFAULT_COMMANDS_DIR`.

Recipes cannot write outside the project, but they do generate code you will run: only pull from sources you trust. Full reference: [commands.md](.agents/skills/crudding/references/commands.md).

## Project templates

Keep a whole project, in any language, as the starting point for others:

```sh
crudding add template ./my-api base-api      # save it in ~/.crudding/templates/
crudding template list
crudding template use base-api shop          # new project in ./shop, renamed throughout
crudding template export base-api            # base-api.zip; on another machine: template import
crudding template pull https://github.com/acme/base-api.git   # [name] [--ref tag] [--path folder]
crudding template update base-api
```

A template brings its own commands, the ones in its `.crudding/commands/`, so `crudding add job send_email` works in every project made from it. `.git`, `.env`, dependency folders and whatever `ignore` lists in `project.crud` are left out. Details: [templates.md](.agents/skills/crudding/references/templates.md).

### Moving a project to another version of its template

When the template lives in a git repository, its tags are its versions. Inside a project made from it:

```sh
crudding update --dry-run            # what would change
crudding update                      # to the newest version (same as: update latest)
crudding update v3                   # to a tag, branch or commit, newer or older
crudding update v3 --force           # where both sides changed the same lines, take the template's; your added lines stay
crudding update --pack iac v2        # update a command pack (crudding commands pull) with the same three-way merge
crudding update --all                # update the template and every command pack recorded in project.crud
crudding update list [--pack iac]
crudding update rollback             # undo the last update (template or pack)
```

Only what changed in the template between the two versions is applied, as a three-way merge: your edits stay. The commands you ran in the project are run again on both versions, so the code they generated follows the new recipes, framework or architecture, with your edits; their migrations never change. Lines you added are kept even next to lines the template changed, between lines it bumped, or at the same spot where it added others (dependencies, routes, with a warning to check for duplicates); changes to different lines stay even when the lines are neighbours; JSON files (`package.json`) are merged key by key; a file the template renamed takes your edits, the commands' records and the `layout` with it; new template migrations are renumbered after yours, and migrations you already have never change or go away, not even with `--force` or when going back to an older version (you get a warning instead, and a conflict when both sides changed it); lockfiles changed on both sides keep your version, to be regenerated. If both sides changed the same lines, the command shows them and fails without writing anything; `--force` takes the template's version of those lines and keeps the lines you only added. `project.crud` records the template and version when the project is created with `template use` from a template downloaded with `template pull`; for older projects, say it once: `crudding update v3 --template base-api --from v2`.

## Scripts and AI agents

Add `--json` to get a single JSON object on stdout (`executed`, `created`, `modified`, `removed`, `edit`, `routes`, `next`, `warnings`); on an error the exit code is 1, the message goes to stderr and the object on stdout carries `error` (and `conflicts`, for an update stopped by them). `crudding info --json` describes the project. `crudding skill` installs the crudding guide for AI agents in `.agents/skills/crudding`.

## Upgrading from earlier versions

A `project.crud` with `version: 2` needs nothing: the next command that changes the project rewrites it with just the commands and creates `.crudding/lock.json`.

Run `crudding init` in projects created before that: it converts their `project.crud` (`version: 1`). The example endpoint that `add endpoint` used to copy becomes a command of the project. Saved templates need nothing, they are converted as they are used. `db`, `auth` and `crud` do not recognize what the old version generated, so use them in new projects.

What changed:

| Before | Now |
| :--- | :--- |
| `add endpoint order` in a project made from a template | the command named after its example: `add item order` (see `crudding commands`) |
| `template_endpoint` in `project.crud` | `crudding commands create` |
| `add endpoint product name:str` | `add crud product name:str` |
| `add endpoint ... --owner` | a field of type `owner`: `add crud note text:str user:owner` |
| `add skill` | `skill` |
| `add auth session`, `api-key` | only JWT |
| `orm:gorm`, `prisma`, `typeorm` | only `orm:sqlalchemy` (Python) |
| `info draw` | removed |

## Project structure

```text
cmd/crudding/        entry point
cmd/genall/          generates every stack, to validate the commands catalog
commands/            official commands catalog (source for the remote repository and local tests)
internal/cli/        command line
internal/command/    the engine: catalog, recipes, add, remove, new
internal/template/   project templates
internal/remote/     downloads from git repositories
internal/patch/      applies a set of changes to a project, with rollback
internal/fields/     typed fields and SQL
internal/manifest/   project.crud and .crudding/lock.json
internal/project/    project names
internal/tui/        interactive menu
internal/test/       tests
```
