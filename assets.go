package crudding

import "embed"

// Skill guarda o guia de uso do crudding para agentes de IA, instalado em outros
// projetos por "crudding skill".
//
//go:embed .agents/skills/crudding
var Skill embed.FS
