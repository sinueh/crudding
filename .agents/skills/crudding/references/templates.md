# Templates de projeto

Um template é um projeto inteiro guardado em `~/.crudding/templates/<nome>/` (ou `$CRUDDING_TEMPLATES_DIR`) para servir de ponto de partida a outros. Qualquer pasta serve, de qualquer linguagem.

```sh
crudding add template ./minha-api api-padrao       # salva a pasta; sem o nome, usa o dela
crudding template list --json
crudding template use api-padrao loja              # cria ./loja
crudding template use api-padrao loja -- tarefa enviar_email   # e já executa comandos
crudding template export api-padrao [destino]      # ./api-padrao.zip
crudding template import api-padrao.zip
crudding template pull <url> [nome] [--ref <branch|tag>] [--path <subpasta>]
crudding template update api-padrao                # só os baixados com pull
```

- **Passe sempre o nome do projeto** em `template use`: sem ele, a CLI pergunta.
- O nome do template é trocado pelo do projeto nos caminhos e nos textos, como foi escrito, em `kebab-case` e em `snake_case`. Evite nomes que sejam palavras comuns do código (`api`, `app`).
- Vão todos os arquivos, menos `.git`, `.env`, `node_modules`, `.venv`, `venv`, `__pycache__` e os padrões de `ignore` no `project.crud` (como no `.gitignore`: `"*.log"`, `"/dist"`). Confira se não há segredos em outros arquivos antes de exportar ou publicar.
- Nada é sobrescrito e links simbólicos são recusados.
- `pull` usa o `git` e as credenciais da máquina, sem pedir senha.

## Comandos do template

O que o projeto novo sabe acrescentar vem de `.crudding/commands/`, que é copiado junto: `crudding commands`, dentro do projeto, lista. Se a stack do `project.crud` for uma do crudding, os comandos embutidos também valem.

O mais comum é um comando que faz cópias de um exemplo que já funciona. Escreva o exemplo e transforme-o em comando:

```sh
crudding commands create tarefa tarefa_exemplo \
  src/tarefas/tarefa_exemplo.py tests/test_tarefa_exemplo.py \
  --register src/tarefas/__init__.py
crudding add tarefa enviar_email       # copia, trocando o nome
crudding remove tarefa tarefa_exemplo  # o exemplo também pode sair
```

- O segundo argumento é o nome do exemplo em `snake_case`. A cópia troca `tarefa_exemplo`, `tarefa-exemplo`, `TarefaExemplo` e `tarefaExemplo`, então use um nome que não apareça com outro sentido.
- Os arquivos (ou pastas) precisam ter o nome do exemplo no caminho.
- `--register` são arquivos compartilhados, como rotas e imports: as linhas que citam o exemplo são repetidas a cada cópia, num marker `crudding:tarefa` posto logo abaixo delas. Deixe cada registro numa linha só. Arquivos sem comentários (JSON) não servem.
- Daí em diante, o que o comando gera está em `.crudding/commands/tarefa/`. Mudou o padrão no exemplo? Mude lá também.

Para algo além de trocar o nome (campos, opções), escreva a receita: [commands.md](commands.md).

## Templates e projetos de versões antigas

Um `project.crud` com `"version": 1` é convertido sozinho ao usar, importar ou baixar o template; o que está salvo não muda. Num projeto já criado, rode `crudding init` nele.

O `template_endpoint` vira um comando, e os textos do projeto que citam `add endpoint` são atualizados. O nome vem do exemplo: `tarefa_exemplo` dá `crudding add tarefa <nome>`, no lugar de `crudding add endpoint <nome>`.
