package vcs

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/WendellAdriel/pico/internal/cache"
	"github.com/WendellAdriel/pico/internal/gitutil"
	"github.com/WendellAdriel/pico/internal/lazyregexp"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/ui"
)

// Perforce is Composer's Util\Perforce: p4 commands against one server for a depot or stream, through
// a client spec it writes, connects and deletes again.
type Perforce struct {
	env  *Env
	path string
	port string
	// depot, branch, user, password and stream are unset until a setting or command gives them.
	depot, branch, user, password, stream *string
	depotType                             string
	client                                string
	uniqueName                            string
	result, errs                          string
}

// NewPerforce is Perforce::create: a client for the server at port, keeping its spec in path.
func NewPerforce(env *Env, repoConfig *phpjson.Array, port, path string) (*Perforce, error) {
	if !validP4Port(port) {
		return nil, &RuntimeError{"Invalid Perforce port (" + port + "), it must be of the form [tcp|ssl:][host:]port"}
	}
	p := &Perforce{env: env, port: port}
	if err := p.InitializePath(path); err != nil {
		return nil, err
	}
	host, _ := os.Hostname()
	p.uniqueName = host + "_" + strconv.FormatInt(time.Now().Unix(), 10)
	if repoConfig == nil {
		return p, nil
	}
	setting := func(key string) *string {
		if value, ok := repoConfig.GetString(key); ok && value != nil {
			s := phpjson.ToString(value)
			return &s
		}
		return nil
	}
	if name := setting("unique_perforce_client_name"); name != nil {
		p.uniqueName = *name
	}
	p.depot, p.branch, p.password = setting("depot"), setting("branch"), setting("p4password")
	if p.user = setting("p4user"); p.user == nil {
		user := p.env.getenv("P4USER")
		p.user = &user
	}
	return p, nil
}

// validP4Port is isValidPort: [tcp|ssl:][host:]port, never an rsh or jsh command.
func validP4Port(url string) bool { return !matchFold(p4Transport, url) && matchFold(p4Port, url) }

// InitializePath is initializePath: where the client spec goes, created when missing.
func (p *Perforce) InitializePath(path string) error {
	p.path = path
	return os.MkdirAll(path, 0o777) // #nosec G301 -- Composer's directory mode; the umask applies.
}

// execute is executeCommand: it keeps stdout as the result and stderr as the error output.
func (p *Perforce) execute(ctx context.Context, dir, stdin string, command []string) bool {
	p.result, p.errs = "", ""
	program, err := gitutil.LookPath(command[0], p.env.Environ)
	if err != nil {
		return false
	}
	cmd := exec.CommandContext(ctx, program, command[1:]...) // #nosec G204 -- p4 with Composer's arguments.
	cmd.Dir, cmd.Env = dir, p.env.Environ
	if dir != "" {
		cmd.Env = gitutil.SetEnv(cmd.Env, "PWD", dir)
	}
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	err = cmd.Run()
	p.result, p.errs = out.String(), errOut.String()
	return err == nil
}

// command is generateP4Command: p4 with the user, the client when useClient, and the port.
func (p *Perforce) command(useClient bool, arguments ...string) []string {
	command := []string{"p4"}
	if p.user != nil {
		command = append(command, "-u", *p.user)
	}
	if useClient {
		command = append(command, "-c", p.Client())
	}
	return append(append(command, "-p", p.port), arguments...)
}

// Client is getClient: composer_perforce_<unique name>_<stream without slashes or @>.
func (p *Perforce) Client() string {
	if p.client == "" {
		clean := strings.NewReplacer("//", "", "/", "_", "@", "").Replace(p.Stream())
		p.client = "composer_perforce_" + p.uniqueName + "_" + clean
	}
	return p.client
}

// SetStream is setStream: a reference such as //depot/stream@label names a stream when it has a
// slash after the depot.
func (p *Perforce) SetStream(stream string) {
	p.stream = &stream
	if strings.LastIndex(stream, "/") > 2 {
		p.depotType = "stream"
	}
}

func (p *Perforce) isStream() bool { return p.depotType == "stream" }

// Stream is getStream: //depot/branch for a stream depot, //depot otherwise.
func (p *Perforce) Stream() string {
	if p.stream == nil {
		stream := "//" + phpjson.Deref(p.depot)
		if p.isStream() {
			stream += "/" + phpjson.Deref(p.branch)
		}
		p.stream = &stream
	}
	return *p.stream
}

// User is getUser, nil when unset.
func (p *Perforce) User() *string { return p.user }

func (p *Perforce) clientSpec() string { return p.path + "/" + p.Client() + ".p4.spec" }

// CleanupClientSpec deletes the client on the server and its spec file.
func (p *Perforce) CleanupClientSpec(ctx context.Context) {
	p.execute(ctx, "", "", p.command(false, "client", "-d", p.Client()))
	_ = os.Remove(p.clientSpec())
}

// Login is p4Login: the user from the setting, P4USER or a prompt, and a login with the password
// from the setting, P4PASSWD or a prompt when the server wants one.
func (p *Perforce) Login(ctx context.Context) error {
	if phpjson.Deref(p.user) == "" {
		user := p.env.getenv("P4USER")
		if user == "" {
			answer, err := p.env.IO.Ask(ctx, ui.Question{Composer: "Enter P4 User:", Title: "Perforce user", Body: "Pico logs in to " + ui.Escape(p.port) + " as this user."}, "")
			if err != nil {
				return err
			}
			user = answer
		}
		p.user = &user
	}
	loggedIn, err := p.loggedIn(ctx)
	if err != nil || loggedIn {
		return err
	}
	password := phpjson.Deref(p.password)
	if p.password == nil {
		if password = p.env.getenv("P4PASSWD"); password == "" {
			if password, err = p.env.IO.AskSecret(ctx, ui.Question{Composer: "Enter password for Perforce user " + phpjson.Deref(p.user) + ": ",
				Title: "Perforce password for <pico-name>" + ui.Escape(phpjson.Deref(p.user)) + "</pico-name>"}); err != nil {
				return err
			}
		}
		p.password = &password
	}
	errs := p.errs
	login := p.command(false, "login", "-a")
	program, lookErr := gitutil.LookPath("p4", p.env.Environ)
	if lookErr == nil {
		cmd := exec.CommandContext(ctx, program, login[1:]...) // #nosec G204 -- p4 login with Composer's arguments.
		cmd.Env, cmd.Stdin = p.env.Environ, strings.NewReader(password)
		if cmd.Run() == nil {
			return nil
		}
	}
	// Composer reports the error output of the login check, not of the login.
	return &RuntimeError{"Error logging in:" + errs}
}

// loggedIn is isLoggedIn: p4 login -s, whose failure names the user or a missing p4.
func (p *Perforce) loggedIn(ctx context.Context) (bool, error) {
	if p.execute(ctx, "", "", p.command(false, "login", "-s")) {
		return true, nil
	}
	if _, err := gitutil.LookPath("p4", p.env.Environ); err != nil {
		return false, &MissingToolError{Tool: "p4", Message: "p4 command not found in path: " + p.errs}
	}
	if strings.Contains(p.errs, phpjson.Deref(p.user)) {
		return false, &RuntimeError{"Invalid user name: " + phpjson.Deref(p.user)}
	}
	if strings.Contains(p.errs, "p4") {
		return false, &RuntimeError{"p4 command not found in path: " + p.errs}
	}
	return false, nil
}

// WriteClientSpec is writeP4ClientSpec: a client rooted at the path, mapping the stream.
func (p *Perforce) WriteClientSpec() error {
	now := time.Now().Format("2006/01/02 15:04:05")
	var spec strings.Builder
	spec.WriteString("Client: " + p.Client() + "\n\n")
	spec.WriteString("Update: " + now + "\n\n")
	spec.WriteString("Access: " + now + "\n")
	spec.WriteString("Owner:  " + phpjson.Deref(p.user) + "\n\n")
	spec.WriteString("Description:\n")
	spec.WriteString("  Created by " + phpjson.Deref(p.user) + " from composer.\n\n")
	spec.WriteString("Root: " + p.path + "\n\n")
	spec.WriteString("Options:  noallwrite noclobber nocompress unlocked modtime rmdir\n\n")
	spec.WriteString("SubmitOptions:  revertunchanged\n\n")
	spec.WriteString("LineEnd:  local\n\n")
	if p.isStream() {
		stream := phpjson.Deref(p.stream)
		if at := strings.Index(stream, "@"); at >= 0 {
			stream = stream[:at]
		}
		spec.WriteString("Stream:\n  " + stream + "\n")
	} else {
		spec.WriteString("View:  " + p.Stream() + "/...  //" + p.Client() + "/... \n")
	}
	return os.WriteFile(p.clientSpec(), []byte(spec.String()), 0o666) // #nosec G306 -- Composer's file mode; the umask applies.
}

// ConnectClient is connectClient: p4 client -i with the spec; Composer ignores how it ends.
func (p *Perforce) ConnectClient(ctx context.Context) {
	spec, _ := os.ReadFile(p.clientSpec())
	errs := p.errs
	p.execute(ctx, "", string(spec), p.command(true, "client", "-i"))
	p.errs = errs
}

// SyncCodeBase is syncCodeBase: p4 sync -f in the path, at the label when there is one.
func (p *Perforce) SyncCodeBase(ctx context.Context, label *string) error {
	if err := p.checkNoFilesBelowSymlinks(ctx, label); err != nil {
		return err
	}
	command := p.command(true, "sync", "-f")
	if label != nil {
		command = append(command, "@"+*label)
	}
	p.execute(ctx, p.path, "", command)
	return nil
}

var (
	fstatRecord      = lazyregexp.New(`\r?\n[\t\n\v\f\r ]*\r?\n`) // PCRE's \s, which has \v.
	fstatClientFile  = lazyregexp.New(`(?m)^\.\.\. clientFile (.+?)\r?$`)
	fstatRemoved     = lazyregexp.New(`(?m)^\.\.\. headAction (?:move/)?(?:delete|purge|archive)\r?$`)
	fstatSymlinkType = lazyregexp.New(`(?m)^\.\.\. headType symlink`)
)

// checkNoFilesBelowSymlinks is assertNoFilesBelowSymlinks (5580a837d): syncing a file below a path that
// is itself a symlink would write it wherever the link points to, so such a source is refused.
func (p *Perforce) checkNoFilesBelowSymlinks(ctx context.Context, label *string) error {
	spec := "//" + p.Client() + "/..."
	if label != nil {
		spec += "@" + *label
	}
	if !p.execute(ctx, "", "", p.command(true, "fstat", "-T", "clientFile,headType,headAction", spec)) {
		return &RuntimeError{"Failed to list the files of the Perforce source " + p.Stream() + ": " + p.errs}
	}
	var files []string
	symlinks := map[string]bool{}
	for _, record := range fstatRecord.Split(p.result, -1) {
		match := fstatClientFile.FindStringSubmatch(record)
		if match == nil || fstatRemoved.MatchString(record) {
			continue
		}
		files = append(files, match[1])
		if fstatSymlinkType.MatchString(record) {
			// Compared case-insensitively, as the target filesystem may be case-insensitive.
			symlinks[asciiLower(match[1])] = true
		}
	}
	if len(symlinks) == 0 {
		return nil
	}
	for _, file := range files {
		dir := asciiLower(file)
		for pos := strings.LastIndex(dir, "/"); pos >= 0; pos = strings.LastIndex(dir, "/") {
			dir = dir[:pos]
			if symlinks[dir] {
				return &RuntimeError{"The Perforce source " + p.Stream() + ` contains the symbolic link "` + file[:len(dir)] + `" as well as files below it ("` + file + `"), which is not supported.`}
			}
		}
	}
	return nil
}

// asciiLower is PHP's strtolower: only ASCII letter bytes change, so byte offsets stay valid in the
// original, even when it is not UTF-8.
func asciiLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + 'a' - 'A'
		}
	}
	return string(b)
}

// FileContent is getFileContent: p4 print of the file at identifier, header line and all.
func (p *Perforce) FileContent(ctx context.Context, file, identifier string) *string {
	path := p.filePath(ctx, file, identifier)
	if path == nil {
		return nil
	}
	p.execute(ctx, "", "", p.command(true, "print", *path))
	if strings.Trim(p.result, phpjson.TrimSet) == "" {
		return nil
	}
	result := p.result
	return &result
}

// filePath is getFilePath: file under identifier, at the change p4 files reports for its label.
func (p *Perforce) filePath(ctx context.Context, file, identifier string) *string {
	at := strings.Index(identifier, "@")
	if at < 0 {
		path := identifier + "/" + file
		return &path
	}
	p.execute(ctx, "", "", p.command(false, "files", identifier[:at]+"/"+file+identifier[at:]))
	if strings.Contains(p.result, "no such file(s).") {
		return nil
	}
	change := strings.Index(p.result, "change")
	if change < 0 {
		return nil
	}
	fields := strings.Split(strings.TrimSpace(p.result[change:]), " ")
	path := identifier[:at] + "/" + file + "@" + field(fields, 1)
	return &path
}

func field(fields []string, i int) string {
	if i < len(fields) {
		return fields[i]
	}
	return ""
}

// Branches is getBranches: one branch, master, at the stream's last change.
func (p *Perforce) Branches(ctx context.Context) *Refs {
	possible := map[string]string{}
	if !p.isStream() {
		possible[phpjson.Deref(p.branch)] = p.Stream()
	} else {
		p.execute(ctx, "", "", p.command(true, "streams", "//"+phpjson.Deref(p.depot)+"/..."))
		for _, line := range strings.Split(p.result, "\n") {
			if bits := strings.Split(line, " "); len(bits) > 4 {
				possible[nonAlnumSpace.ReplaceAllString(bits[4], "")] = bits[1]
			}
		}
	}
	p.execute(ctx, "", "", p.command(false, "changes", p.Stream()+"/..."))
	last := strings.Split(strings.Split(p.result, "\n")[0], " ")
	refs := &Refs{}
	refs.Set("master", possible[phpjson.Deref(p.branch)]+"@"+field(last, 1))
	return refs
}

// Tags is getTags: each label as the stream at the label.
func (p *Perforce) Tags(ctx context.Context) *Refs {
	p.execute(ctx, "", "", p.command(true, "labels"))
	tags := &Refs{}
	for _, line := range strings.Split(p.result, "\n") {
		if strings.Contains(line, "Label") {
			tags.Set(field(strings.Split(line, " "), 1), p.Stream()+"@"+field(strings.Split(line, " "), 1))
		}
	}
	return tags
}

// CheckStream is checkStream: the depot's type from p4 depots.
func (p *Perforce) CheckStream(ctx context.Context) bool {
	p.execute(ctx, "", "", p.command(false, "depots"))
	for _, line := range strings.Split(p.result, "\n") {
		if !strings.Contains(line, "Depot") {
			continue
		}
		if fields := strings.Split(line, " "); field(fields, 1) == phpjson.Deref(p.depot) {
			p.depotType = field(fields, 3)
			return p.isStream()
		}
	}
	return false
}

// changeList is getChangeList: the newest change at the reference's label, "" without one.
func (p *Perforce) changeList(ctx context.Context, reference string) string {
	at := strings.Index(reference, "@")
	if at < 0 {
		return ""
	}
	p.execute(ctx, "", "", p.command(true, "changes", "-m1", reference[at:]))
	if !strings.HasPrefix(p.result, "Change") {
		return ""
	}
	return field(strings.Split(p.result, " "), 1)
}

// CommitLogs is getCommitLogs: p4 filelog between the two references' changes.
func (p *Perforce) CommitLogs(ctx context.Context, from, to string) string {
	fromChange := p.changeList(ctx, from)
	if fromChange == "" {
		return ""
	}
	toChange := p.changeList(ctx, to)
	if toChange == "" {
		return ""
	}
	main := from[:strings.Index(from, "@")] + "/..."
	p.execute(ctx, "", "", p.command(true, "filelog", main+"@"+fromChange+","+toChange))
	return p.result
}

// PerforceDriver reads a Perforce depot through a client in cache-vcs-dir.
type PerforceDriver struct {
	base
	depot, branch string
	perforce      *Perforce
}

// NewPerforceDriver configures a perforce driver for repoConfig's url, the server's port.
func NewPerforceDriver(_ context.Context, env *Env, repoConfig *phpjson.Array) *PerforceDriver {
	d := &PerforceDriver{base: newBase(env, repoConfig)}
	d.self = d
	return d
}

// Initialize logs in and connects a client for the depot.
func (d *PerforceDriver) Initialize(ctx context.Context) error {
	d.depot = phpjson.ToString(d.repoConfig.Value("depot"))
	if branch := d.repoConfig.Value("branch"); phpjson.Truthy(branch) {
		d.branch = phpjson.ToString(branch)
	}
	vcsDir, err := d.env.Config.Get("cache-vcs-dir", 0)
	if err != nil {
		return err
	}
	if !cache.IsUsable(phpjson.ToString(vcsDir)) {
		return &RuntimeError{"PerforceDriver requires a usable cache directory, and it looks like you set it to be disabled"}
	}
	if d.perforce, err = NewPerforce(d.env, d.repoConfig, d.url, phpjson.ToString(vcsDir)+"/"+d.depot); err != nil {
		return err
	}
	if err := d.perforce.Login(ctx); err != nil {
		return err
	}
	d.perforce.CheckStream(ctx)
	if err := d.perforce.WriteClientSpec(); err != nil {
		return err
	}
	d.perforce.ConnectClient(ctx)
	return nil
}

// FileContent is the file as p4 print shows it.
func (d *PerforceDriver) FileContent(ctx context.Context, file, identifier string) (*string, error) {
	if strings.HasPrefix(identifier, "-") {
		return nil, &RuntimeError{"Invalid perforce identifier detected. Identifier must not start with a -, given: " + identifier}
	}
	return d.perforce.FileContent(ctx, file, identifier), nil
}

// ChangeDate is unknown for Perforce.
func (d *PerforceDriver) ChangeDate(context.Context, string) (*time.Time, error) { return nil, nil }

// RootIdentifier is the branch setting.
func (d *PerforceDriver) RootIdentifier(context.Context) (string, error) { return d.branch, nil }

// Branches is master at the depot's last change.
func (d *PerforceDriver) Branches(ctx context.Context) (*Refs, error) {
	return d.perforce.Branches(ctx), nil
}

// Tags are the server's labels.
func (d *PerforceDriver) Tags(ctx context.Context) (*Refs, error) { return d.perforce.Tags(ctx), nil }

// Dist is none: Perforce depots install from source.
func (d *PerforceDriver) Dist(context.Context, string) (*phpjson.Array, error) { return nil, nil }

// Source is the perforce source at identifier, with the user that read it.
func (d *PerforceDriver) Source(identifier string) *phpjson.Array {
	source := phpjson.NewArray()
	source.SetString("type", "perforce")
	source.SetString("url", d.repoConfig.Value("url"))
	source.SetString("reference", identifier)
	if user := d.perforce.User(); user != nil {
		source.SetString("p4user", *user)
	} else {
		source.SetString("p4user", nil)
	}
	return source
}

// HasComposerFile is whether //depot/<identifier>'s composer.json decodes to something.
func (d *PerforceDriver) HasComposerFile(ctx context.Context, identifier string) (bool, error) {
	content := d.perforce.FileContent(ctx, "composer.json", "//"+d.depot+"/"+identifier)
	if content == nil {
		return false, nil
	}
	// json_decode, so the p4 print header makes it null.
	decoded, err := phpjson.DecodeString(*content, true)
	return err == nil && phpjson.Truthy(decoded), nil
}

// Cleanup deletes the client.
func (d *PerforceDriver) Cleanup() {
	if d.perforce != nil {
		d.perforce.CleanupClientSpec(context.Background())
		d.perforce = nil
	}
}

// SupportsPerforce is PerforceDriver::supports with Perforce::checkServerExists.
func SupportsPerforce(ctx context.Context, env *Env, url string, deep bool) (bool, error) {
	if !deep && !matchFold(perforceURL, url) {
		return false, nil
	}
	if !validP4Port(url) {
		return false, nil
	}
	_, ok := probe(ctx, env, "", "p4", "-p", url, "info", "-s")
	return ok, nil
}

// PerforceDownloader is Composer's PerforceDownloader: a client synced into the package folder.
// Like Composer's, one Perforce connection serves every package of the run.
type PerforceDownloader struct {
	env      *Env
	perforce *Perforce
}

// NewPerforceDownloader returns a downloader running p4 in env.
func NewPerforceDownloader(env *Env) *PerforceDownloader { return &PerforceDownloader{env: env} }

// Download needs nothing ahead of the sync.
func (d *PerforceDownloader) Download(_ context.Context, pkg SourcePackage) error {
	return eachURL(d.env, pkg, func(string) error { return nil })
}

// Install is doInstall: a client for the reference's stream, synced at its label, then deleted.
func (d *PerforceDownloader) Install(ctx context.Context, pkg SourcePackage, path string) error {
	writeInline(d.env, "  - Installing <info>"+pkg.PrettyName+"</info> (<comment>"+pkg.FullPrettyVersion+"</comment>): ")
	return eachURL(d.env, pkg, func(u string) error { return d.install(ctx, pkg, path, u) })
}

func (d *PerforceDownloader) install(ctx context.Context, pkg SourcePackage, path, u string) error {
	ref := pkg.Reference
	if err := checkReference(ref); err != nil {
		return err
	}
	var label *string
	if at := strings.Index(ref, "@"); at >= 0 {
		value := ref[at+1:]
		label = &value
	}
	d.env.IO.WriteErrorAt(ui.Normal, "Cloning "+ref)
	if d.perforce != nil {
		if err := d.perforce.InitializePath(path); err != nil {
			return err
		}
	} else {
		// Composer reads the repository's settings only from a VCS repository, which never loads a
		// Perforce package, so the connection starts without them.
		perforce, err := NewPerforce(d.env, nil, u, path)
		if err != nil {
			return err
		}
		d.perforce = perforce
	}
	d.perforce.SetStream(ref)
	if err := d.perforce.Login(ctx); err != nil {
		return err
	}
	if err := d.perforce.WriteClientSpec(); err != nil {
		return err
	}
	d.perforce.ConnectClient(ctx)
	// The client goes even when the sync fails, as the downloader's finally does.
	defer d.perforce.CleanupClientSpec(ctx)
	return d.perforce.SyncCodeBase(ctx, label)
}

// Update is doUpdate, which installs the target over the files, then the logs in verbose mode.
func (d *PerforceDownloader) Update(ctx context.Context, initial, target SourcePackage, path string) error {
	line := target.UpdateLine
	if line == "" {
		line = "Upgrading <info>" + target.PrettyName + "</info> (<comment>" + initial.FullPrettyVersion + "</comment> => <comment>" + target.FullPrettyVersion + "</comment>)"
	}
	writeInline(d.env, "  - "+line+": ")
	err := eachURL(d.env, target, func(u string) error { return d.install(ctx, target, path, u) })
	if err != nil || !verbose(d.env.IO) {
		return err
	}
	return writeCommitLogs(d.env, func(from, to string) (string, error) {
		for _, reference := range []string{from, to} {
			if err := checkReference(reference); err != nil {
				return "", err
			}
		}
		return d.perforce.CommitLogs(ctx, from, to), nil
	}, initial.Reference, target.Reference)
}

// LocalChanges is never known: Composer says so and goes on.
func (d *PerforceDownloader) LocalChanges(context.Context, string) (string, error) {
	d.env.IO.WriteErrorAt(ui.Normal, "Perforce driver does not check for local changes before overriding")
	return "", nil
}

// Prepare empties the folder for an install; local changes never stop an update or uninstall.
func (d *PerforceDownloader) Prepare(ctx context.Context, operation string, _ SourcePackage, path string) error {
	if operation == "install" {
		return emptyDirectory(path)
	}
	return refuseChanges(ctx, d, path)
}

// Cleanup has nothing to reapply.
func (d *PerforceDownloader) Cleanup(context.Context, string, string) error { return nil }

var nonAlnumSpace = lazyregexp.New(`[^A-Za-z0-9 ]`)
