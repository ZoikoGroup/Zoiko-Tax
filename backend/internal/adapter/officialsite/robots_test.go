package officialsite

import (
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestRobotsRulesAreObeyed(t *testing.T) {
	for name, tc := range map[string]struct {
		robots  string
		allowed []string
		refused []string
		delay   time.Duration
	}{
		"nothing":           {robots: "", allowed: []string{"/", "/a?b=c"}},
		"everyone, nothing": {robots: "User-agent: *\nDisallow:", allowed: []string{"/a"}},
		"everyone, all":     {robots: "User-agent: *\nDisallow: /", refused: []string{"/", "/a", "/a?b"}},
		"another program":   {robots: "User-agent: OtherBot\nDisallow: /", allowed: []string{"/a"}},
		"this program by name": {robots: "User-agent: *\nDisallow: /\n\nUser-agent: zoikotax-sourcewatch/2 \nDisallow: /private # why\nCrawl-delay: 30\n",
			allowed: []string{"/a"}, refused: []string{"/private/x"}, delay: 30 * time.Second},
		"this program allowed nothing": {robots: "User-agent: ZoikoTax-SourceWatch\nDisallow: /\nUser-agent: *\nAllow: /", refused: []string{"/a"}},
		"a name that only starts the same": {robots: "User-agent: ZoikoTax-SourceWatcher\nDisallow: /\nUser-agent: Zoiko\nDisallow: /",
			allowed: []string{"/a"}},
		"a group of several":       {robots: "User-agent: OtherBot\nUser-agent: *\nDisallow: /x", allowed: []string{"/a"}, refused: []string{"/x"}},
		"groups are put together":  {robots: "User-agent: *\nDisallow: /x\nUser-agent: Other\nDisallow: /\nUser-agent: *\nDisallow: /y", allowed: []string{"/a"}, refused: []string{"/x", "/y"}},
		"the delay ends the names": {robots: "User-agent: *\nCrawl-delay: 5\nUser-agent: Other\nDisallow: /", allowed: []string{"/a"}, delay: 5 * time.Second},
		"the longest rule counts": {robots: "User-agent: *\nDisallow: /laws\nAllow: /laws/open\nDisallow: /laws/open/draft",
			allowed: []string{"/laws/open", "/law"}, refused: []string{"/laws", "/laws/open/draft/1"}},
		"allowed when both are as long": {robots: "User-agent: *\nDisallow: /a\nAllow: /a", allowed: []string{"/a"}},
		"wildcards": {robots: "User-agent: *\nDisallow: /*.pdf$\nDisallow: /*?print=\nDisallow: /a*/z",
			allowed: []string{"/x.pdf?v=1", "/a", "/z"}, refused: []string{"/x.pdf", "/b/y.pdf", "/p?print=1", "/abc/z"}},
		"an end":                  {robots: "User-agent: *\nDisallow: /a$", allowed: []string{"/ab"}, refused: []string{"/a"}},
		"an end after a star":     {robots: "User-agent: *\nDisallow: /a*b$", allowed: []string{"/ab/c"}, refused: []string{"/ab", "/a/b/b"}},
		"spelled in escapes":      {robots: "User-agent: *\nDisallow: /%7euser/%c3%a9", refused: []string{"/~user/é", "/~user/%C3%A9"}},
		"Windows line ends":       {robots: "\ufeffUser-agent: *\r\nDisallow: /x\r\n", allowed: []string{"/a"}, refused: []string{"/x"}},
		"what it does not know":   {robots: "Sitemap: https://a.example/s.xml\nnonsense\nUser-agent: *\nHost: a\nDisallow: /x\nCrawl-delay: soon\nCrawl-delay: -4\nCrawl-delay: NaN", refused: []string{"/x"}},
		"a delay beyond counting": {robots: "User-agent: *\nCrawl-delay: 1e300", allowed: []string{"/"}, delay: 24 * time.Hour},
		"a rule before any name":  {robots: "Disallow: /", allowed: []string{"/a"}},
	} {
		r := parseRobots(tc.robots, product)
		if r.delay != tc.delay {
			t.Errorf("%s: delay %v, want %v", name, r.delay, tc.delay)
		}
		for want, paths := range map[bool][]string{true: tc.allowed, false: tc.refused} {
			for _, p := range paths {
				u, err := url.Parse("https://a.example" + p)
				if err != nil {
					t.Fatal(err)
				}
				if r.allows(u) != want {
					t.Errorf("%s: %s allowed = %v", name, p, !want)
				}
			}
		}
	}
	if u, _ := url.Parse("https://a.example"); parseRobots("User-agent: *\nDisallow: /", product).allows(u) {
		t.Error("an address with no path is the front page")
	}
}

func FuzzRobotsIsReadWithoutFailing(f *testing.F) {
	f.Add("User-agent: *\nDisallow: /a*b$\nCrawl-delay: 3", "/a%2")
	f.Fuzz(func(t *testing.T, robots, path string) {
		if len(robots)+len(path) > 1<<12 {
			t.Skip()
		}
		if u, err := url.Parse("https://a.example/" + strings.TrimPrefix(path, "/")); err == nil {
			parseRobots(robots, product).allows(u)
		}
	})
}
