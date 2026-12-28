package crudding

import "embed"

// Commands guarda os comandos que vêm no binário, no mesmo formato dos que o
// usuário escreve em .crudding/commands.
//
//go:embed all:commands
var Commands embed.FS

// Skill guarda o guia de uso do crudding para agentes de IA, instalado em outros
// projetos por "crudding skill".
//
//go:embed .agents/skills/crudding
var Skill embed.FS
