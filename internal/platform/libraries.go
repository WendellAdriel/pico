package platform

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/WendellAdriel/pico/internal/lazyregexp"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/version"
)

// infoPattern compiles one of PlatformRepository's patterns. PCRE's \s also matches \v, so the
// patterns spell it as a class.
func infoPattern(pattern string) *regexp.Regexp { return regexp.MustCompile(pattern) }

var (
	amqpLibrabbitmq   = infoPattern(`(?im)^librabbitmq version => (?<version>.+)$`)
	amqpProtocol      = infoPattern(`(?im)^AMQP protocol version => (?<version>.+)$`)
	bzip2Version      = infoPattern(`(?im)^BZip2 Version => (?<version>.*),`)
	curlSSL           = infoPattern(`(?im)^SSL Version => (?<library>[^\r\n/]+)/(?<version>[^\r\n]+?)\r?$`)
	secureTransport   = infoPattern(`^\(securetransport\) ([a-z0-9]+)`)
	curlSSH           = infoPattern(`(?im)^libSSH Version => (?<library>[^\r\n/]+)/(?<version>.+?)(?:/.*)?$`)
	curlZlib          = infoPattern(`(?im)^ZLib Version => (?<version>.+)$`)
	dateTimelib       = infoPattern(`(?im)^timelib version => (?<version>.+)$`)
	dateZoneSource    = infoPattern(`(?im)^Timezone Database => (?<source>internal|external)$`)
	dateZoneinfo      = infoPattern(`(?im)^"Olson" Timezone Database Version => (?<version>.+?)(?:\.system)?$`)
	fileinfoLibmagic  = infoPattern(`(?im)^libmagic => (?<version>.+)$`)
	gdLibjpeg         = infoPattern(`(?im)^libJPEG Version => (?<version>.+?)(?: compatible)?$`)
	gdLibpng          = infoPattern(`(?im)^libPNG Version => (?<version>.+)$`)
	gdFreetype        = infoPattern(`(?im)^FreeType Version => (?<version>.+)$`)
	gdLibxpm          = infoPattern(`(?im)^libXpm Version => (?<versionId>\d+)$`)
	intlICU           = infoPattern(`(?im)^ICU version => (?<version>.+)$`)
	intlTZData        = infoPattern(`(?im)^ICU TZData version => (?<version>.*)$`)
	imagickVersion    = infoPattern(`^ImageMagick (?<version>[\d.]+)(?:-(?<patch>\d+))?`)
	ldapVendorVersion = infoPattern(`(?im)^Vendor Version => (?<versionId>\d+)$`)
	ldapVendorName    = infoPattern(`(?im)^Vendor Name => (?<vendor>.+)$`)
	mbstringLibmbfl   = infoPattern(`(?im)^libmbfl version => (?<version>.+)$`)
	mbstringOniguruma = infoPattern(`(?im)^(?:oniguruma|Multibyte regex \(oniguruma\)) version => (?<version>.+)$`)
	memcachedLibrary  = infoPattern(`(?im)^libmemcached version => (?<version>.+)$`)
	opensslText       = infoPattern(`(?i)^(?:OpenSSL|LibreSSL)?[\t\n\v\f\r ]*(?<version>[^\t\n\v\f\r ]+)`)
	pcreLeading       = infoPattern(`^([^\t\n\v\f\r ]+).*`)
	pcreUnicode       = infoPattern(`(?im)^PCRE Unicode Version => (?<version>.+)$`)
	mysqlndVersion    = infoPattern(`(?mi)^(?:Client API version|Version) => mysqlnd (?<version>.+?) `)
	mongodbLibmongoc  = infoPattern(`(?im)^libmongoc bundled version => (?<version>.+)$`)
	mongodbLibbson    = infoPattern(`(?im)^libbson bundled version => (?<version>.+)$`)
	pgsqlLibpq        = infoPattern(`(?im)^PostgreSQL\(libpq\) Version => (?<version>.*)$`)
	pqLibpq           = infoPattern(`(?im)^libpq => (?<compiled>.+) => (?<linked>.+)$`)
	sqliteLibrary     = infoPattern(`(?im)^SQLite Library => (?<version>.+)$`)
	ssh2Libssh2       = infoPattern(`(?im)^libssh2 version => (?<version>.+)$`)
	xslLibxml         = infoPattern(`(?im)^libxslt compiled against libxml Version => (?<version>.+)$`)
	yamlLibyaml       = infoPattern(`(?im)^LibYAML Version => (?<version>.+)$`)
	zlibLinked        = infoPattern(`(?im)^Linked Version => (?<version>.+)$`)
)

// group returns a named group of a match, and whether it took part in the match.
func group(re *regexp.Regexp, s, name string) (string, bool) {
	m := re.FindStringSubmatchIndex(s)
	if m == nil {
		return "", false
	}
	i := re.SubexpIndex(name)
	if i < 0 || m[2*i] < 0 {
		return "", false
	}
	return s[m[2*i]:m[2*i+1]], true
}

// addLibraries is the library half of PlatformRepository::initialize for one loaded extension.
func (r *Repository) addLibraries(rt phpRuntime, name string) error {
	lib := func(libName string, pretty any, description string, replaces, provides []string) {
		_ = r.addLibrary(libName, pretty, description, replaces, provides)
	}
	matched := func(re *regexp.Regexp, text, group_ string) any {
		if v, ok := group(re, text, group_); ok {
			return v
		}
		return nil
	}

	switch name {
	case "amqp":
		info := rt.info(name)
		lib(name+"-librabbitmq", matched(amqpLibrabbitmq, info, "version"), "AMQP librabbitmq version", nil, nil)
		if v, ok := group(amqpProtocol, info, "version"); ok {
			lib(name+"-protocol", strings.ReplaceAll(v, "-", "."), "AMQP protocol version", nil, nil)
		}

	case "bz2":
		lib(name, matched(bzip2Version, rt.info(name), "version"), "", nil, nil)

	case "curl":
		if rt.facts.CurlVersion != nil {
			lib(name, *rt.facts.CurlVersion, "", nil, nil)
		}
		info := rt.info(name)
		// Unversioned backends such as "Schannel" are not reported; the library cannot span lines (#12615).
		if library, ok := group(curlSSL, info, "library"); ok {
			sslVersion, _ := group(curlSSL, info, "version")
			library = asciiLower(library)
			if library == "openssl" {
				parsed, fips := ParseOpenssl(sslVersion)
				suffix, provides := "", []string(nil)
				if fips {
					suffix, provides = "-fips", []string{"curl-openssl"}
				}
				lib(name+"-openssl"+suffix, nullable(parsed), "curl OpenSSL version ("+deref(parsed)+")", nil, provides)
			} else {
				short, sslLib := library, "curl-openssl"
				if strings.HasPrefix(library, "(securetransport)") {
					if m := secureTransport.FindStringSubmatch(library); m != nil {
						short, sslLib = "securetransport", "curl-"+m[1]
					}
				}
				lib(name+"-"+short, sslVersion, "curl "+library+" version ("+sslVersion+")", []string{sslLib}, nil)
			}
		}
		if library, ok := group(curlSSH, info, "library"); ok {
			sshVersion, _ := group(curlSSH, info, "version")
			lib(name+"-"+asciiLower(library), sshVersion, "curl "+library+" version", nil, nil)
		}
		lib(name+"-zlib", matched(curlZlib, info, "version"), "curl zlib version", nil, nil)

	case "date":
		info := rt.info(name)
		lib(name+"-timelib", matched(dateTimelib, info, "version"), "date timelib version", nil, nil)
		if source, ok := group(dateZoneSource, info, "source"); ok {
			if zoneinfo, ok := group(dateZoneinfo, info, "version"); ok {
				// ext/timezonedb replaces the bundled zoneinfo database when it provides it.
				if source == "external" && slices.Contains(rt.facts.Extensions, "timezonedb") {
					lib("timezonedb-zoneinfo", zoneinfo, `zoneinfo ("Olson") database for date (replaced by timezonedb)`, []string{name + "-zoneinfo"}, nil)
				} else {
					lib(name+"-zoneinfo", zoneinfo, `zoneinfo ("Olson") database for date`, nil, nil)
				}
			}
		}

	case "fileinfo":
		lib(name+"-libmagic", matched(fileinfoLibmagic, rt.info(name), "version"), "fileinfo libmagic version", nil, nil)

	case "gd":
		lib(name, rt.constant("GD_VERSION"), "", nil, nil)
		info := rt.info(name)
		if v, ok := group(gdLibjpeg, info, "version"); ok {
			lib(name+"-libjpeg", nullable(ParseLibjpeg(v)), "libjpeg version for gd", nil, nil)
		}
		lib(name+"-libpng", matched(gdLibpng, info, "version"), "libpng version for gd", nil, nil)
		lib(name+"-freetype", matched(gdFreetype, info, "version"), "freetype version for gd", nil, nil)
		if v, ok := group(gdLibxpm, info, "versionId"); ok {
			lib(name+"-libxpm", convertVersionID(phpjson.ToInt(v)), "libxpm version for gd", nil, nil)
		}

	case "gmp":
		lib(name, rt.constant("GMP_VERSION"), "", nil, nil)

	case "iconv":
		lib(name, rt.constant("ICONV_VERSION"), "", nil, nil)

	case "intl":
		info := rt.info(name)
		description := "The ICU unicode and globalization support library"
		if rt.hasConstant("INTL_ICU_VERSION") {
			lib("icu", rt.constant("INTL_ICU_VERSION"), description, nil, nil)
		} else if v, ok := group(intlICU, info, "version"); ok {
			lib("icu", v, description, nil, nil)
		}
		if v, ok := group(intlTZData, info, "version"); ok {
			if zoneinfo := ParseZoneinfoVersion(v); zoneinfo != nil {
				lib("icu-zoneinfo", *zoneinfo, `zoneinfo ("Olson") database for icu`, nil, nil)
			}
		}
		if rt.facts.ResourceBundleVersion != nil {
			lib("icu-cldr", *rt.facts.ResourceBundleVersion, "ICU CLDR project version", nil, nil)
		}
		if rt.facts.IntlUnicodeVersion != nil {
			lib("icu-unicode", *rt.facts.IntlUnicodeVersion, "ICU unicode version", nil, nil)
		}

	case "imagick":
		if rt.facts.ImagickVersion != nil {
			text := *rt.facts.ImagickVersion
			if v, ok := group(imagickVersion, text, "version"); ok {
				if patch, ok := group(imagickVersion, text, "patch"); ok {
					v += "." + patch
				}
				lib(name+"-imagemagick", v, "", []string{"imagick"}, nil)
			}
		}

	case "ldap":
		info := rt.info(name)
		if id, ok := group(ldapVendorVersion, info, "versionId"); ok {
			if vendor, ok := group(ldapVendorName, info, "vendor"); ok {
				lib(name+"-"+asciiLower(vendor), convertVersionID(phpjson.ToInt(id)), vendor+" version of ldap", nil, nil)
			}
		}

	case "libxml":
		// ext/dom, ext/simplexml, ext/xmlreader and ext/xmlwriter use the libxml of ext/libxml.
		var provides []string
		for _, extension := range rt.facts.Extensions {
			if slices.Contains([]string{"dom", "simplexml", "xml", "xmlreader", "xmlwriter"}, extension) {
				provides = append(provides, extension+"-libxml")
			}
		}
		lib(name, rt.constant("LIBXML_DOTTED_VERSION"), "libxml library version", nil, provides)

	case "mbstring":
		info := rt.info(name)
		lib(name+"-libmbfl", matched(mbstringLibmbfl, info, "version"), "mbstring libmbfl version", nil, nil)
		// MB_ONIGURUMA_VERSION is deprecated as of PHP 8.6, where reading it emits a notice.
		if rt.facts.PHPVersionID < 80600 && rt.hasConstant("MB_ONIGURUMA_VERSION") {
			lib(name+"-oniguruma", rt.constant("MB_ONIGURUMA_VERSION"), "mbstring oniguruma version", nil, nil)
		} else if v, ok := group(mbstringOniguruma, info, "version"); ok {
			lib(name+"-oniguruma", v, "mbstring oniguruma version", nil, nil)
		}

	case "memcached":
		lib(name+"-libmemcached", matched(memcachedLibrary, rt.info(name), "version"), "libmemcached version", nil, nil)

	case "openssl":
		text := phpjson.ToString(rt.constant("OPENSSL_VERSION_TEXT"))
		if v, ok := group(opensslText, text, "version"); ok {
			parsed, fips := ParseOpenssl(v)
			suffix, provides := "", []string(nil)
			if fips {
				suffix, provides = "-fips", []string{name}
			}
			lib(name+suffix, nullable(parsed), text, nil, provides)
		}

	case "pcre":
		lib(name, pcreLeading.ReplaceAllString(phpjson.ToString(rt.constant("PCRE_VERSION")), "$1"), "", nil, nil)
		lib(name+"-unicode", matched(pcreUnicode, rt.info(name), "version"), "PCRE Unicode version support", nil, nil)

	case "mysqlnd", "pdo_mysql":
		lib(name+"-mysqlnd", matched(mysqlndVersion, rt.info(name), "version"), "mysqlnd library version for "+name, nil, nil)

	case "mongodb":
		info := rt.info(name)
		lib(name+"-libmongoc", matched(mongodbLibmongoc, info, "version"), "libmongoc version of mongodb", nil, nil)
		lib(name+"-libbson", matched(mongodbLibbson, info, "version"), "libbson version of mongodb", nil, nil)

	case "pgsql", "pdo_pgsql":
		if name == "pgsql" && rt.hasConstant("PGSQL_LIBPQ_VERSION") {
			lib("pgsql-libpq", rt.constant("PGSQL_LIBPQ_VERSION"), "libpq for pgsql", nil, nil)
			break
		}
		lib(name+"-libpq", matched(pgsqlLibpq, rt.info(name), "version"), "libpq for "+name, nil, nil)

	case "pq":
		lib(name+"-libpq", matched(pqLibpq, rt.info(name), "linked"), "libpq for "+name, nil, nil)

	case "rdkafka":
		if rt.hasConstant("RD_KAFKA_VERSION") {
			// MM.mm.rr.xx in hex; the pre-release id xx is 0xff even for RCs, so it is ignored.
			v := phpjson.ToInt(rt.constant("RD_KAFKA_VERSION"))
			lib(name+"-librdkafka", fmt.Sprintf("%d.%d.%d", (v&0x7F000000)>>24, (v&0x00FF0000)>>16, (v&0x0000FF00)>>8), "librdkafka for "+name, nil, nil)
		}

	case "libsodium", "sodium":
		if rt.hasConstant("SODIUM_LIBRARY_VERSION") {
			lib("libsodium", rt.constant("SODIUM_LIBRARY_VERSION"), "", nil, nil)
		}

	case "sqlite3", "pdo_sqlite":
		lib(name+"-sqlite", matched(sqliteLibrary, rt.info(name), "version"), "", nil, nil)

	case "ssh2":
		lib(name+"-libssh2", matched(ssh2Libssh2, rt.info(name), "version"), "", nil, nil)

	case "xsl":
		lib("libxslt", rt.constant("LIBXSLT_DOTTED_VERSION"), "", []string{"xsl"}, nil)
		lib("libxslt-libxml", matched(xslLibxml, rt.info("xsl"), "version"), "libxml version libxslt is compiled against", nil, nil)

	case "yaml":
		lib(name+"-libyaml", matched(yamlLibyaml, rt.info("yaml"), "version"), "libyaml version of yaml", nil, nil)

	case "zip":
		if rt.hasConstant("ZipArchive::LIBZIP_VERSION") {
			lib(name+"-libzip", rt.constant("ZipArchive::LIBZIP_VERSION"), "", []string{"zip"}, nil)
		}

	case "zlib":
		if rt.hasConstant("ZLIB_VERSION") {
			lib(name, rt.constant("ZLIB_VERSION"), "", nil, nil)
		} else if v, ok := group(zlibLinked, rt.info(name), "version"); ok {
			lib(name, v, "", nil, nil)
		}
	}
	return nil
}

var (
	opensslVersion = lazyregexp.New(`^(?<version>[0-9.]+)(?<patch>[a-z]{0,2})(?<suffix>(?:-?(?:dev|pre|alpha|beta|rc|fips)[\d]*)*)(?:-\w+)?(?: \(.+?\))?\n?$`)
	libjpegVersion = lazyregexp.New(`^(?<major>\d+)(?<minor>[a-z]*)\n?$`)
	zoneinfoYear   = lazyregexp.New(`^(?<year>\d{4})(?<revision>[a-z]*)\n?$`)
	opensslSuffix  = strings.NewReplacer("-fips", "", "-pre", "-alpha")
)

// ParseOpenssl is Version::parseOpenssl: OpenSSL 1's "1.0.2k" becomes 1.0.2.11, and a fips suffix is
// reported separately.
func ParseOpenssl(text string) (*string, bool) {
	m := opensslVersion.FindStringSubmatch(text)
	if m == nil {
		return nil, false
	}
	base, patch, suffix := m[1], m[2], m[3]
	letters := ""
	if version.VersionCompare(base, "3.0.0", "<") {
		letters = "." + strconv.Itoa(alphaToInt(patch))
	}
	fips := strings.Contains(suffix, "fips")
	suffix = opensslSuffix.Replace("-" + strings.TrimLeft(suffix, "-"))
	parsed := strings.TrimRight(base+letters+suffix, "-")
	return &parsed, fips
}

// ParseLibjpeg is Version::parseLibjpeg: "9c" becomes 9.3.
func ParseLibjpeg(text string) *string {
	m := libjpegVersion.FindStringSubmatch(text)
	if m == nil {
		return nil
	}
	parsed := m[1] + "." + strconv.Itoa(alphaToInt(m[2]))
	return &parsed
}

// ParseZoneinfoVersion is Version::parseZoneinfoVersion: "2019c" becomes 2019.3.
func ParseZoneinfoVersion(text string) *string {
	m := zoneinfoYear.FindStringSubmatch(text)
	if m == nil {
		return nil
	}
	parsed := m[1] + "." + strconv.Itoa(alphaToInt(m[2]))
	return &parsed
}

// alphaToInt counts letters from a: "" is 0, "a" is 1, "zg" is 33.
func alphaToInt(alpha string) int {
	total := 0
	for i := range len(alpha) {
		total += int(alpha[i]) - 'a' + 1
	}
	return total
}

// convertVersionID turns libxpm's and OpenLDAP's base-100 version ids into major.minor.patch.
func convertVersionID(id int64) string {
	return fmt.Sprintf("%d.%d.%d", id/10000, (id/100)%100, id%100)
}

func nullable(s *string) any {
	if s == nil {
		return nil
	}
	return *s
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
