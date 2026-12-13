package doctor

import (
	"errors"
	"fmt"

	"github.com/NoobforAl/vgo/internal/config/load"
	"github.com/NoobforAl/vgo/internal/config/source"
)

// checkProjectConfig loads and validates the configuration of the project
// around the working directory.
func (d Doctor) checkProjectConfig() Result {
	const fix = "run \"vgo validate\" to see the details"
	r := Result{ID: "project-config"}

	loaded, err := load.Load(d.Platform, d.PluginTypes)
	if errors.Is(err, load.ErrNoEnvironment) {
		r.Status, r.Message = Skip, "no Vagrantfile here or in any directory above"
		return r
	}
	if err != nil {
		r.Status, r.Message, r.Fix = Fail, "the configuration cannot be loaded", fix
		return r
	}

	var problems, warnings int
	for _, diag := range append(loaded.Warnings, loaded.Env.Validate()...) {
		if diag.Severity == source.Error {
			problems++
		} else {
			warnings++
		}
	}
	switch {
	case problems > 0:
		r.Status, r.Fix = Fail, fix
		r.Message = fmt.Sprintf("%s has %d error(s)", loaded.ProjectFile, problems)
	case warnings > 0:
		r.Status, r.Fix = Warn, fix
		r.Message = fmt.Sprintf("%s is valid, with %d warning(s)", loaded.ProjectFile, warnings)
	default:
		r.Status, r.Message = OK, loaded.ProjectFile+" is valid"
	}
	return r
}
