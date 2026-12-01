package cli

// runOutdated is OutdatedCommand: show --latest with the outdated flags passed through, run again as a
// new command line so show loads the project and its plugins itself.
func runOutdated(c *Context) error {
	in := c.Input
	tokens := []string{"show", "--latest"}
	for _, name := range []string{"no-interaction", "no-plugins", "no-scripts", "no-cache"} {
		if in.OptionBool(name) {
			tokens = append(tokens, "--"+name)
		}
	}
	if !in.OptionBool("all") {
		tokens = append(tokens, "--outdated")
	}
	if in.OptionBool("direct") {
		tokens = append(tokens, "--direct")
	}
	if pkg, ok := in.Argument("package").(string); ok {
		tokens = append(tokens, pkg)
	}
	for _, name := range []string{"strict", "major-only", "minor-only", "patch-only", "locked", "no-dev", "sort-by-age"} {
		if in.OptionBool(name) {
			tokens = append(tokens, "--"+name)
		}
	}
	if period, ok := in.Option("cooldown-period").(string); ok {
		tokens = append(tokens, "--cooldown-period="+period)
	}
	for _, req := range optionStrings(in, "ignore-platform-req") {
		tokens = append(tokens, "--ignore-platform-req="+req)
	}
	if in.OptionBool("ignore-platform-reqs") {
		tokens = append(tokens, "--ignore-platform-reqs")
	}
	tokens = append(tokens, "--format="+in.OptionString("format"))
	for _, name := range optionStrings(in, "ignore") {
		tokens = append(tokens, "--ignore="+name)
	}

	var running *Command
	c.App.reportName = "outdated"
	defer func() { c.App.reportName = "" }()
	code, err := c.App.runComposer(c.Ctx, &Input{tokens: tokens}, c.IO, c.Env, &running)
	if err != nil {
		return err
	}
	if code != 0 {
		return &ExitError{Code: code}
	}
	return nil
}
