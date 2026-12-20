package schemas

import "embed"

// TaskSchemas embeds all declarative JSON task definitions under schemas/tasks.
//
//go:embed tasks/*.json
var TaskSchemas embed.FS
