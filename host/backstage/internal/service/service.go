package service

func Run(loop func(stop <-chan struct{})) int {
	return platformRun(loop)
}

func Install() error { return platformInstall() }
func Uninstall() error { return platformUninstall() }
