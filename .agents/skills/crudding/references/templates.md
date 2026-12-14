# Templates de projeto (`init`, `add template`, `template`)

Qualquer pasta de projeto pode ser salva como template em `~/.crudding/templates/` (ou `$CRUDDING_TEMPLATES_DIR`) e reutilizada.

```sh
crudding init                                   # grava ou atualiza o project.crud da pasta atual
crudding add template ./meu-projeto meu-template # salva a pasta como template
crudding template list                          # lista os templates salvos
crudding template use meu-template novo-projeto  # cria um projeto a partir do template
crudding template export meu-template [destino]  # empacota em .zip (padrão ./meu-template.zip)
crudding template import ./meu-template.zip     # instala um .zip em ~/.crudding/templates/
```

## Notas

- `crudding init` numa pasta sem `project.crud` grava `architecture: "custom"`. A chave `ignore` do `project.crud` lista o que fica de fora de `directories` e `files`.
- `crudding add db` não funciona em `architecture: "custom"`.
- `add/remove endpoint` funciona em qualquer projeto cujo `project.crud` tenha `template_endpoint` (`name`, `files`, `register`) preenchido: o endpoint de exemplo é copiado trocando o nome em `snake_case`, `kebab-case`, `camelCase` e `PascalCase`, e as linhas que o citam nos arquivos de `register` são duplicadas.
- `export` e `import` nunca sobrescrevem e recusam symlinks.
