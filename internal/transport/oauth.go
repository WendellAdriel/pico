package transport

import (
	"context"
	"errors"
	"net/url"
	"os/exec"
	"strconv"
	"strings"

	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/ui"
)

// The interactive token prompts of Composer's GitHub, GitLab, Bitbucket and Forgejo helpers.

func (a *Auth) authSourceNames() string {
	names := a.config.AuthSource.Name()
	if a.config.LocalAuthSource != nil {
		names = a.config.LocalAuthSource.Name() + " OR " + names
	}
	return names
}

// askLocalStore asks whether a token goes to the project's auth.json, when there is one.
func (a *Auth) askLocalStore(ctx context.Context) (bool, error) {
	if a.config.LocalAuthSource == nil {
		return false, nil
	}
	return a.io.Confirm(ctx, ui.Question{Composer: "A local auth config source was found, do you want to store the token there?",
		Title: "Save the token in the project's auth.json?", Body: "No saves it in the global auth.json.",
		Choices: []ui.Choice{{Key: "y", Label: "Yes, in the project"}, {Key: "n", Label: "No, globally"}}}, true)
}

func (a *Auth) writeLines(lines ...string) {
	for _, line := range lines {
		a.writeError(ui.Normal, line)
	}
}

// manualNotice is a credential prompt that ended without a usable answer: Composer's lines, the last
// pointing to command, which saves the credential by hand.
func manualNotice(n ui.Notice, command string) ui.Notice {
	n.Composer += "\n" + `You can also add it manually later by using "` + command + `"`
	return n.WithTry(ui.Escape(command))
}

// tokenNote is str_replace('%20', '+', rawurlencode($note)).
func tokenNote(note string) string {
	var b strings.Builder
	for i := range len(note) {
		c := note[i]
		if c == '-' || c == '_' || c == '.' || c == '~' || isDigit(c) || (c|0x20 >= 'a' && c|0x20 <= 'z') {
			b.WriteByte(c)
			continue
		}
		if c == ' ' {
			b.WriteByte('+')
			continue
		}
		b.WriteString("%" + strings.ToUpper(strconv.FormatUint(uint64(c)>>4, 16)+strconv.FormatUint(uint64(c)&15, 16)))
	}
	return b.String()
}

func (a *Auth) githubInteractive(ctx context.Context, origin, message string) (bool, error) {
	if message != "" {
		a.writeError(ui.Normal, message)
	}
	note := "Pico"
	if exposed, _ := a.config.Get("github-expose-hostname", 0); exposed == true {
		if host, err := exec.CommandContext(ctx, "hostname").Output(); err == nil {
			note += " on " + strings.TrimSpace(string(host))
		}
	}
	note = tokenNote(note + " " + a.now().Format("2006-01-02 1504"))
	a.writeLines(
		"You need to provide a GitHub access token.",
		`Tokens will be stored in plain text in "`+a.authSourceNames()+`" for future use by Pico.`,
		"Due to the security risk of tokens being exfiltrated, use tokens with short expiration times and only the minimum permissions necessary.",
		"",
		"Carefully consider the following options in order:",
		"",
		"1. When you don't use 'vcs' type 'repositories' in composer.json and do not need to clone source or download dist files",
		"from private GitHub repositories over HTTPS, use a fine-grained token with read-only access to public information.",
		"Use the following URL to create such a token:",
		"https://"+origin+"/settings/personal-access-tokens/new?name="+note,
		"",
		"2. When all relevant _private_ GitHub repositories belong to a single user or organisation, use a fine-grained token with",
		`repository "content" read-only permissions. You can start with the following URL, but you may need to change the resource owner`,
		"to the right user or organisation. Additionally, you can scope permissions down to apply only to selected repositories.",
		"https://"+origin+"/settings/personal-access-tokens/new?contents=read&name="+note,
		"",
		`3. A "classic" token grants broad permissions on your behalf to all repositories accessible by you.`,
		"This may include write permissions, even though not needed by Pico. Use it only when you need to access",
		"private repositories across multiple organisations at the same time and using directory-specific authentication sources",
		"is not an option. You can generate a classic token here:",
		"https://"+origin+"/settings/tokens/new?scopes=repo&description="+note,
		"",
		"For additional information, check https://getcomposer.org/doc/articles/authentication-for-private-packages.md#github-oauth",
	)
	local, err := a.askLocalStore(ctx)
	if err != nil {
		return false, err
	}
	token, err := a.io.AskSecret(ctx, ui.Question{Composer: "Token (hidden): ", Title: "GitHub token for <pico-name>" + ui.Escape(origin) + "</pico-name>"})
	if err != nil {
		return false, err
	}
	manual := "pico config --global --auth github-oauth.github.com <token>"
	if token = strings.TrimSpace(token); token == "" {
		a.notify(ui.Normal, manualNotice(ui.Warning("<warning>No token given, aborting.</warning>", "No token saved", "The prompt got an empty answer."), manual))
		return false, nil
	}
	a.set(origin, token, "x-oauth-basic")
	apiURL := origin + "/api/v3/"
	if origin == "github.com" {
		apiURL = "api.github.com/"
	}
	if _, err := a.downloader.Get(ctx, "https://"+apiURL, Options{NoAuthRetry: true}); err != nil {
		if code := StatusCode(err); code == 401 || code == 403 {
			a.notify(ui.Normal, manualNotice(ui.Failure("<error>Invalid token provided.</error>", "GitHub rejected the token", "It may be mistyped, expired, or missing a scope."), manual))
			return false, nil
		}
		return false, err
	}
	source := a.config.AuthSource
	if local {
		source = a.config.LocalAuthSource
	}
	if a.config.Source != nil {
		if err := a.config.Source.RemoveConfigSetting("github-oauth." + origin); err != nil {
			return false, err
		}
	}
	if err := source.AddConfigSetting("github-oauth."+origin, token); err != nil {
		return false, err
	}
	a.writeError(ui.Normal, "<info>Token stored successfully.</info>")
	return true, nil
}

func (a *Auth) gitlabInteractive(ctx context.Context, scheme, origin, message string) (bool, error) {
	if message != "" {
		a.writeError(ui.Normal, message)
	}
	tokensLink := scheme + "://" + origin + "/-/user_settings/personal_access_tokens"
	a.writeLines(
		`A token will be created and stored in "`+a.authSourceNames()+`", your password will never be stored`,
		"To revoke access to this token you can visit:",
		scheme+"://"+origin+"/-/user_settings/applications",
		"Alternatively you can setup an personal access token on:",
		tokensLink,
		`and store it under "gitlab-token" see https://getcomposer.org/doc/articles/authentication-for-private-packages.md#gitlab-token for more details.`,
		"https://getcomposer.org/doc/articles/authentication-for-private-packages.md#gitlab-token",
		"for more details.",
	)
	local, err := a.askLocalStore(ctx)
	if err != nil {
		return false, err
	}
	for range 5 {
		username, err := a.io.Ask(ctx, ui.Question{Composer: "Username: ", Title: "GitLab username for <pico-name>" + ui.Escape(origin) + "</pico-name>"}, "")
		if err != nil {
			return false, err
		}
		pass, err := a.io.AskSecret(ctx, ui.Question{Composer: "Password: ", Title: "GitLab password"})
		if err != nil {
			return false, err
		}
		form := url.Values{"username": {username}, "password": {pass}, "grant_type": {"password"}}
		token, err := a.gitlabToken(ctx, scheme+"://"+origin+"/oauth/token", form)
		if err != nil {
			code := StatusCode(err)
			if code != 401 && code != 403 {
				return false, err
			}
			switch {
			case code == 403:
				a.writeError(ui.Normal, "Maximum number of login attempts exceeded. Please try again later.")
			case jsonField(transportBody(err), "error") == "invalid_grant":
				a.writeError(ui.Normal, "Bad credentials. If you have two factor authentication enabled you will have to manually create a personal access token")
			default:
				a.writeError(ui.Normal, "Bad credentials.")
			}
			a.writeLines(`You can also manually create a personal access token enabling the "read_api" scope at:`, tokensLink,
				`Add it using "pico config --global --auth gitlab-token.`+origin+` <token>"`)
			continue
		}
		a.writeError(ui.Normal, "Token successfully created")
		source := a.config.AuthSource
		if local {
			source = a.config.LocalAuthSource
		}
		return true, a.storeGitLabToken(source.AddConfigSetting, origin, token)
	}
	return false, errors.New("Invalid GitLab credentials 5 times in a row, aborting.")
}

// GitLabTokenExpired is GitLab::isOAuthExpired.
func (a *Auth) GitLabTokenExpired(origin string) bool {
	v, _ := a.config.Get("gitlab-oauth", 0)
	expires := phpjson.Path(v, origin, "expires-at")
	return expires != nil && phpjson.ToInt(expires) < a.now().Unix()
}

// RefreshGitLabToken is GitLab::authorizeOAuthRefresh.
func (a *Auth) RefreshGitLabToken(ctx context.Context, scheme, origin string) bool {
	v, _ := a.config.Get("gitlab-oauth", 0)
	refresh := phpjson.Path(v, origin, "refresh-token")
	if refresh == nil {
		a.writeError(ui.Normal, "Couldn't refresh access token: No GitLab refresh token present for "+origin+".")
		return false
	}
	form := url.Values{"refresh_token": {phpjson.ToString(refresh)}, "grant_type": {"refresh_token"}}
	token, err := a.gitlabToken(ctx, scheme+"://"+origin+"/oauth/token", form)
	if err != nil {
		a.writeError(ui.Normal, "Couldn't refresh access token: "+err.Error())
		return false
	}
	a.writeError(ui.VeryVerbose, "GitLab token successfully refreshed")
	a.writeError(ui.VeryVerbose, "To revoke access to this token you can visit "+scheme+"://"+origin+"/-/user_settings/applications")
	return a.storeGitLabToken(a.config.AuthSource.AddConfigSetting, origin, token) == nil
}

func (a *Auth) gitlabToken(ctx context.Context, tokenURL string, form url.Values) (*phpjson.Array, error) {
	resp, err := a.downloader.Get(ctx, tokenURL, Options{
		NoAuthRetry: true,
		Method:      "POST",
		Headers:     []string{"Content-Type: application/x-www-form-urlencoded"},
		Body:        []byte(form.Encode()),
	})
	if err != nil {
		return nil, err
	}
	decoded, err := resp.DecodeJSON()
	if err != nil {
		return nil, err
	}
	token, _ := decoded.(*phpjson.Array)
	if token == nil {
		token = phpjson.NewObject()
	}
	return token, nil
}

func (a *Auth) storeGitLabToken(add func(string, any) error, origin string, token *phpjson.Array) error {
	access, _ := token.GetString("access_token")
	a.set(origin, phpjson.ToString(access), "oauth2")
	if !token.Has("expires_in") {
		return add("gitlab-oauth."+origin, access)
	}
	created, _ := token.GetString("created_at")
	expiresIn, _ := token.GetString("expires_in")
	refresh, _ := token.GetString("refresh_token")
	value := phpjson.NewObject()
	value.SetString("expires-at", phpjson.ToInt(created)+phpjson.ToInt(expiresIn))
	value.SetString("refresh-token", refresh)
	value.SetString("token", access)
	return add("gitlab-oauth."+origin, value)
}

func (a *Auth) bitbucketInteractive(ctx context.Context, origin, message string) (bool, error) {
	if message != "" {
		a.writeError(ui.Normal, message)
	}
	a.writeLines(
		"Follow the instructions here:",
		"https://support.atlassian.com/bitbucket-cloud/docs/use-oauth-on-bitbucket-cloud/",
		`to create a consumer. It will be stored in "`+a.authSourceNames()+`" for future use by Pico.`,
		`Ensure you enter a "Callback URL" (http://example.com is fine) or it will not be possible to create an Access Token (this callback url will not be used by pico)`,
	)
	// Composer asks, then stores the consumer in the global auth.json either way.
	if _, err := a.askLocalStore(ctx); err != nil {
		return false, err
	}
	manual := "pico config --global --auth bitbucket-oauth.bitbucket.org <consumer-key> <consumer-secret>"
	key, err := a.io.AskSecret(ctx, ui.Question{Composer: "Consumer Key (hidden): ", Title: "Bitbucket consumer key"})
	if err != nil {
		return false, err
	}
	if key = strings.TrimSpace(key); key == "" || key == "0" {
		a.notify(ui.Normal, manualNotice(ui.Warning("<warning>No consumer key given, aborting.</warning>", "No consumer key saved", "The prompt got an empty answer."), manual))
		return false, nil
	}
	secret, err := a.io.AskSecret(ctx, ui.Question{Composer: "Consumer Secret (hidden): ", Title: "Bitbucket consumer secret"})
	if err != nil {
		return false, err
	}
	if secret = strings.TrimSpace(secret); secret == "" || secret == "0" {
		a.notify(ui.Normal, manualNotice(ui.Warning("<warning>No consumer secret given, aborting.</warning>", "No consumer secret saved", "The prompt got an empty answer."), manual))
		return false, nil
	}
	a.set(origin, key, secret)
	token, err := a.bitbucketAccessToken(ctx)
	if err != nil || token == nil {
		return false, err
	}
	if err := a.storeBitbucketConsumer(origin, key, secret, token); err != nil {
		return false, err
	}
	if err := a.config.AuthSource.RemoveConfigSetting("http-basic." + origin); err != nil {
		return false, err
	}
	a.writeError(ui.Normal, "<info>Consumer stored successfully.</info>")
	return true, nil
}

// bitbucketRequestToken is Bitbucket::requestToken: an access token for an OAuth consumer.
func (a *Auth) bitbucketRequestToken(ctx context.Context, origin, key, secret string) (string, error) {
	v, _ := a.config.Get("bitbucket-oauth", 0)
	access := phpjson.Path(v, origin, "access-token")
	expiration := phpjson.Path(v, origin, "access-token-expiration")
	if access != nil && expiration != nil && a.now().Unix() <= phpjson.ToInt(expiration) {
		return phpjson.ToString(access), nil
	}
	a.set(origin, key, secret)
	token, err := a.bitbucketAccessToken(ctx)
	if err != nil || token == nil {
		return "", err
	}
	if err := a.storeBitbucketConsumer(origin, key, secret, token); err != nil {
		return "", err
	}
	accessToken, _ := token.GetString("access_token")
	return phpjson.ToString(accessToken), nil
}

func (a *Auth) bitbucketAccessToken(ctx context.Context) (*phpjson.Array, error) {
	resp, err := a.downloader.Get(ctx, BitbucketTokenURL, Options{NoAuthRetry: true, Method: "POST", Body: []byte("grant_type=client_credentials")})
	if err != nil {
		switch StatusCode(err) {
		case 400:
			a.notify(ui.Normal, ui.Failure("<error>Invalid OAuth consumer provided.</error>\nThis can have three reasons:\n"+
				"1. You are authenticating with a bitbucket username/password combination\n"+
				"2. You are using an OAuth consumer, but didn't configure a (dummy) callback url\n"+
				"3. You are using an OAuth consumer, but didn't configure it as private consumer",
				"Bitbucket rejected the OAuth consumer",
				"Use an OAuth consumer, not a username and password.",
				"The consumer needs a callback URL, even a dummy one, and must be private."))
			return nil, nil
		case 401, 403:
			a.notify(ui.Normal, manualNotice(ui.Failure("<error>Invalid OAuth consumer provided.</error>", "Bitbucket rejected the OAuth consumer", "Its key or secret is wrong, or it lacks access."),
				"pico config --global --auth bitbucket-oauth.bitbucket.org <consumer-key> <consumer-secret>"))
			return nil, nil
		}
		return nil, err
	}
	decoded, err := resp.DecodeJSON()
	if err != nil {
		return nil, err
	}
	token, _ := decoded.(*phpjson.Array)
	if token == nil || !token.Isset("expires_in") || !token.Isset("access_token") {
		return nil, errors.New("Expected a token configured with expires_in and access_token present, got " + phpjson.MustEncode(decoded, 0))
	}
	access, _ := token.GetString("access_token")
	a.bitbucketToken = phpjson.ToString(access)
	return token, nil
}

// storeBitbucketConsumer writes the consumer and its token to the global auth.json, as Composer does
// whichever source was chosen.
func (a *Auth) storeBitbucketConsumer(origin, key, secret string, token *phpjson.Array) error {
	if a.config.Source != nil {
		if err := a.config.Source.RemoveConfigSetting("bitbucket-oauth." + origin); err != nil {
			return err
		}
	}
	access, _ := token.GetString("access_token")
	expiresIn, _ := token.GetString("expires_in")
	consumer := phpjson.NewObject()
	consumer.SetString("consumer-key", key)
	consumer.SetString("consumer-secret", secret)
	consumer.SetString("access-token", access)
	consumer.SetString("access-token-expiration", a.now().Unix()+phpjson.ToInt(expiresIn))
	return a.config.AuthSource.AddConfigSetting("bitbucket-oauth."+origin, consumer)
}

// ForgejoInteractive is Forgejo::authorizeOAuthInteractively.
func (a *Auth) ForgejoInteractive(ctx context.Context, origin, message string) (bool, error) {
	if message != "" {
		a.writeError(ui.Normal, message)
	}
	a.writeLines(
		"Setup a personal access token with repository:read permissions on:",
		"https://"+origin+"/user/settings/applications",
		`Tokens will be stored in plain text in "`+a.authSourceNames()+`" for future use by Pico.`,
		"For additional information, check https://getcomposer.org/doc/articles/authentication-for-private-packages.md#forgejo-token",
	)
	local, err := a.askLocalStore(ctx)
	if err != nil {
		return false, err
	}
	username, err := a.io.Ask(ctx, ui.Question{Composer: "Username: ", Title: "Forgejo username for <pico-name>" + ui.Escape(origin) + "</pico-name>"}, "")
	if err != nil {
		return false, err
	}
	token, err := a.io.AskSecret(ctx, ui.Question{Composer: "Token (hidden): ", Title: "Forgejo token"})
	if err != nil {
		return false, err
	}
	manual := "pico config --global --auth forgejo-token." + origin + " <username> <token>"
	username, token = strings.TrimSpace(username), strings.TrimSpace(token)
	if username == "" || token == "" {
		a.notify(ui.Normal, manualNotice(ui.Warning("<warning>No username/token given, aborting.</warning>", "No token saved", "The prompt needs both a username and a token."), manual))
		return false, nil
	}
	a.set(origin, username, token)
	if _, err := a.downloader.Get(ctx, "https://"+origin+"/api/v1/version", Options{NoAuthRetry: true}); err != nil {
		if code := StatusCode(err); code == 401 || code == 403 || code == 404 {
			a.notify(ui.Normal, manualNotice(ui.Failure("<error>Invalid access token provided.</error>", ui.Escape(origin+" rejected the token"), "It may be mistyped, expired, or missing access."), manual))
			return false, nil
		}
		return false, err
	}
	source := a.config.AuthSource
	if local {
		source = a.config.LocalAuthSource
	}
	if a.config.Source != nil {
		if err := a.config.Source.RemoveConfigSetting("forgejo-token." + origin); err != nil {
			return false, err
		}
	}
	value := phpjson.NewObject()
	value.SetString("username", username)
	value.SetString("token", token)
	if err := source.AddConfigSetting("forgejo-token."+origin, value); err != nil {
		return false, err
	}
	a.writeError(ui.Normal, "<info>Token stored successfully.</info>")
	return true, nil
}

func jsonField(body []byte, name string) string {
	decoded, err := phpjson.Decode(body, true)
	if err != nil {
		return ""
	}
	return phpjson.ToString(phpjson.Path(decoded, name))
}

func transportBody(err error) []byte {
	var te *TransportError
	if errors.As(err, &te) {
		return te.Body
	}
	return nil
}

// StatusCode returns the HTTP status of a failed request, or 0.
func StatusCode(err error) int {
	var te *TransportError
	if errors.As(err, &te) {
		return te.StatusCode
	}
	return 0
}
