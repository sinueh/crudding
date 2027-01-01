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
crudding template update api-padrao                # só os baixados com pull; não mexe nos projetos
```

- **Passe sempre o nome do projeto** em `template use`: sem ele, a CLI pergunta.
- O nome do template é trocado pelo do projeto nos caminhos e nos textos, como foi escrito, em `kebab-case` e em `snake_case`, só como palavra inteira: um template `api` muda `api/`, `api_test.go` e `api :=`, mas não `fastapi` nem `apiKey`. Em nomes compostos (mais de uma palavra, como `java-starter`), também troca `PascalCase` (`JavaStarterApplication` → `OrderServiceApplication`), `camelCase` (`javaStarterConfig` → `orderServiceConfig`) e a forma sem separador (`javastarter` → `orderservice`, útil em pacotes Java/Kotlin); em nomes simples com 3+ caracteres (como `demo`), troca `PascalCase` no início de identificadores (`DemoApplication` → `OrderServiceApplication`), sem alterar ocorrências no meio (`MyDemo`). Mesmo assim, evite nomes que sejam palavras comuns do código (`api`, `app`): uma variável `api` também vira o nome do projeto. Os nomes dos comandos não mudam, nem os das receitas em `.crudding/commands/`: um template `base` ou `crud` continua com os comandos `base` e `crud`.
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

- O segundo argumento é o nome do exemplo em `snake_case`. A cópia troca `tarefa_exemplo`, `tarefa-exemplo`, `TarefaExemplo` e `tarefaExemplo` (inclusive com sufixo plural simples `s`, como `listTarefaExemplos` ou `/api/tarefa-exemplos`), então use um nome que não apareça com outro sentido.
- Os arquivos (ou pastas) precisam ter o nome do exemplo no caminho.
- `--register` são arquivos compartilhados, como rotas e imports: ele gera um template (`existing: true`) em `.crudding/commands/<comando>/_register/` com `{{slot "..."}}` no lugar das linhas do exemplo (preservando slots do `base`, se houver) e preenche `slots` na receita, sem deixar comentários de marcação no arquivo final. Deixe cada registro numa linha só. Arquivos JSON não servem em `--register` (use `merge` na receita). Se várias receitas diferentes precisarem escrever no mesmo arquivo compartilhado (ou se você for remover o exemplo mantendo outra receita), mova o `files` com `"existing": true` para uma receita `once: true` chamada via `use` por todas elas.
- Daí em diante, o que o comando gera está em `.crudding/commands/tarefa/`. Mudou o padrão no exemplo? Mude lá também.

Para algo além de trocar o nome (campos, opções), escreva a receita: [commands.md](commands.md).

## Levar um projeto a outra versão do template

Vale para templates que estão num repositório git (pode ser uma pasta local: `crudding template pull ../api-padrao`). As versões são as tags: `git tag v3`. Dentro do projeto:

```sh
crudding update list                          # as versões; mostra a atual e a mais nova (--pack <pacote> para pacotes)
crudding update --dry-run                     # o que mudaria, sem gravar
crudding update                               # a mais nova; o mesmo que crudding update latest
crudding update v3                            # uma tag (ou 3), branch ou commit, mais novo ou mais antigo
crudding update v3 --force                    # nos conflitos, fica com o do template
crudding update --pack iac v2                 # atualiza um pacote de comandos (crudding commands pull) com merge 3-vias
crudding update --all                         # atualiza o template e todos os pacotes registrados no project.crud
crudding update rollback                      # desfaz o último; repita para os anteriores
```

- **Mais nova** é a maior tag de versão (`v3`, `3.1`, `v3.1.4`), sem contar pré-lançamentos (`v4.0.0-rc.1`). Sem tags, é o topo da branch padrão. Um projeto que está numa branch (`crudding update main`) vai ao topo dela.
- O update gera o projeto nas duas versões e aplica só a diferença. O que o projeto mudou fica, inclusive os comandos executados nele.
- **O código dos comandos do projeto também vai para a versão nova.** Os comandos que o projeto executou (`crudding add`) são executados de novo nas duas versões do template, e a diferença vai para o projeto como a do resto: se a receita mudou, ou o template trocou de framework ou de arquitetura, o código deles muda junto, com o que o projeto mudou nele. As migrações deles não mudam, porque já podem ter sido aplicadas. Um comando que não roda na versão nova (a receita saiu, ou falha) fica como está, com um aviso.
- **O que não veio do template fica**: o update leva ao projeto o boilerplate novo sem mexer no que o projeto acrescentou.
  - Linhas acrescentadas ao lado de um trecho que o outro lado mudou ficam: um template que sobe a versão de um pacote (`fastapi>=0.115`) num projeto que acrescentou outros logo abaixo (os comandos ou à mão) sobe o pacote e mantém os do projeto.
  - Linhas acrescentadas pelos dois lados no mesmo ponto (ou separadas só por linhas em branco) ficam todas, as do template primeiro, com um aviso para conferir a ordem e se os dois não acrescentaram a mesma coisa (ex.: duas rotas `/health`).
  - Uma linha posta entre outras que o outro lado trocou uma por uma fica no mesmo lugar: um pacote acrescentado (`go get`) entre dois que o template subiu de versão.
  - Mudanças em linhas diferentes, mesmo vizinhas (o template mudou a linha 1, e o projeto, a 2), ficam as duas.
  - Arquivos `.json` (`package.json`) são juntados chave por chave: dependências novas dos dois lados ficam todas, e só é conflito uma chave que os dois mudaram para valores diferentes. Um JSON com comentários vai pelo merge de linhas.
  - Um arquivo que o template renomeou (o conteúdo é parecido) leva junto o que o projeto mudou nele, e o registro dos comandos (o `.crudding/lock.json`, para o `remove`) e o `layout` do `project.crud` passam para o nome novo. Vale também para um arquivo que o template renomeou à mão (`git mv`), sem que o lock dele acompanhasse.
  - Migrações novas do template em `migrations/*.sql` que não vêm depois das do projeto são renumeradas, com aviso. Nos updates seguintes, a renumerada continua sendo a mesma do template: não é criada de novo. (A detecção automática de migrações no `update`/`rollback` e em `{{.Migration}}` considera apenas arquivos `NNNNNN_*.sql` dentro de `migrations/`.)
  - Uma migração que o projeto já tem nunca muda nem sai, nem com `--force` nem voltando a uma versão sem ela: o banco pode já tê-la aplicada. Ela fica, com um aviso; para levar uma mudança do template, crie uma migração nova. Se os dois lados a mudaram (o template passou a executar, com outros campos, um comando que o projeto já tinha), é um conflito: com `--force`, o código do comando vai para o do template, mas a migração continua a do projeto, e a migração nova com o que mudou na tabela fica com você.
  - Lockfiles (`go.sum`, `package-lock.json`, `yarn.lock`, `pnpm-lock.yaml`, `poetry.lock`, `uv.lock`, `composer.lock`, `Cargo.lock`, `Gemfile.lock`, `gradle.lockfile`, `packages.lock.json`...) mudados dos dois lados ficam como no projeto, com um aviso do comando que os gera de novo.
  - O fim de linha (`\r\n` no Windows) não conta como mudança.
- **Conflitos**: se os dois lados mudaram a mesma linha (ou criaram o mesmo arquivo com conteúdos diferentes, a não ser que um só acrescente linhas ao outro: aí fica o maior), o comando mostra os dois lados e falha, sem gravar nada, nem nos outros arquivos. Com `--force`, nessas linhas fica a do template, e as que o projeto só acrescentou no trecho continuam (uma linha que só mudou nos espaços, como colunas realinhadas por um formatador, não conta como mudada); refaça depois o que ainda for preciso nele. Um binário mudado dos dois lados também é conflito. O `--dry-run` não falha: no `--json`, `conflicts` traz cada trecho (`path`, `project`, `template`). Sem ele, o `--json` traz os mesmos `conflicts` e um `error`, com código de saída 1. O `rollback` segue a mesma regra, e nele `--force` fica com o de antes do update.
- **Avisos**: um arquivo que saiu do template mas foi alterado no projeto não é apagado, e o aviso diz o que o projeto acrescentou nele (ex.: um pacote no `requirements.txt` que o template trocou pelo `pyproject.toml`: leve-o para o novo); um que o projeto apagou não volta, nem um que a versão nova da receita cria para um comando que o projeto removeu; um comando do projeto que não roda na versão nova fica como está; um campo do `project.crud` mudado dos dois lados fica como no projeto. Valem também com `--force`.
- **Rollback** não usa a rede: o que cada update mudou fica em `.crudding/updates/`, fora do git. Por isso só funciona na cópia do projeto em que o update foi feito; nas outras, use `crudding update <versão>` ou o `git revert`. O que mudou depois do update é mantido. Ele devolve tudo como era, inclusive apagando as migrações que o update trouxe, e avisa de cada uma: rode antes com `--dry-run` e, se o banco já as aplicou, desfaça-as com o `.down.sql`.
- `crudding update --pack <pacote>` atualiza apenas o projeto atual (arquivos e `project.crud`), sem alterar a cópia do pacote em `~/.crudding/commands/<pacote>`; para novos `crudding add` usarem a versão nova, rode também `crudding commands update <pacote>`.
- O `project.crud` registra o template e a versão (campo `template`) ao usar um template baixado com `pull`. Num projeto mais antigo, informe uma vez: `crudding update v3 --template api-padrao --from v2`.

Se o erro for que a versão atual não existe mais no repositório (push forçado, outro repositório), informe a mais próxima com `--from`.

## Templates e projetos de versões antigas

Um `project.crud` com `"version": 1` é convertido sozinho ao usar um template já salvo (sem alterar o salvo) ou ao salvá-lo/importá-lo/baixá-lo (`add template`, `import`, `pull` convertem a cópia salva sem alterar a pasta de origem). Num projeto já criado, rode `crudding init` nele.

O `template_endpoint` (`{"name": "tarefa_exemplo", "files": ["..."], "register": ["..."]}`) vira um comando, e os textos do projeto que citam `add endpoint` são atualizados. O nome vem do exemplo: `tarefa_exemplo` dá `crudding add tarefa <nome>`, no lugar de `crudding add endpoint <nome>`.
