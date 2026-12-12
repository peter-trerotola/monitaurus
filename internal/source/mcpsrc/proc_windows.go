//go:build windows

package mcpsrc

// baseEnvKeys is the minimal environment every stdio server gets before
// [Config.EnvPass] and [Config.Env] are added. The Windows set is wider
// because a launcher there reads several of these to find anything at all.
var baseEnvKeys = []string{
	"PATH", "PATHEXT", "SYSTEMROOT", "WINDIR", "TEMP", "TMP",
	"USERPROFILE", "APPDATA", "LOCALAPPDATA", "COMSPEC",
}

// shellArgv wraps a server command line for execution.
func shellArgv(cmd string) []string { return []string{"cmd", "/C", cmd} }
