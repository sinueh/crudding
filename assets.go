package crudding

import "embed"

//go:embed all:templates
var Templates embed.FS

// Skill guarda o guia de uso do crudding para agentes de IA
// (.agents/skills/crudding), instalado em outros projetos por "crudding add skill".
//
//go:embed .agents/skills/crudding
var Skill embed.FS
