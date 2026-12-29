package execution

// OpenTestApp uses the production composition root for integration fixtures.
// The external test package supplies it to avoid an app-to-execution import cycle.
var OpenTestApp func(dir, workdir string, key <-chan string) (*Service, func(), error)

var OpenStore func(dir, workdir string) (*Store, error)
