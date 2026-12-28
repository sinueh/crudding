package cli

import (
	"errors"

	"github.com/sinueh/crudding/internal/command"
)

// ParseSteps separa "db postgres -- crud product name:str" em comandos.
func ParseSteps(args []string) ([]command.Step, error) {
	if len(args) == 0 {
		return nil, nil
	}
	var steps []command.Step
	start := 0
	for index := 0; index <= len(args); index++ {
		if index < len(args) && args[index] != "--" {
			continue
		}
		part := args[start:index]
		if len(part) == 0 {
			return nil, errors.New(`falta um comando entre os "--"`)
		}
		steps = append(steps, command.Step{Command: part[0], Args: part[1:]})
		start = index + 1
	}
	return steps, nil
}
