package switches_test

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
	"uuid"

	"github.com/permitio/permit-mcp/v2/internal/switches"
)

const (
	idA = "aaaaaaaa-0000-4000-8000-00000000000a"
	idB = "bbbbbbbb-0000-4000-8000-00000000000b"

	// onlyA is a right file, and setA the line of the log for it.
	onlyA = `{"changes": true, "organizations": ["` + idA + `"]}`
	setA  = `level=INFO msg="the switches are set" changes=true organizations=1` +
		" every_organization=false\n"

	maxSize = 64 << 10
)

var orgA, orgB = uuid.MustParse(idA), uuid.MustParse(idB)

// log is what a File logs, without the times.
type log struct {
	mu   sync.Mutex
	text strings.Builder
}

func (l *log) Write(line []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.text.Write(line)
}

// take returns what was logged since the last call.
func (l *log) take() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	defer l.text.Reset()
	return l.text.String()
}

func (l *log) logger() *slog.Logger {
	return slog.New(slog.NewTextHandler(l, &slog.HandlerOptions{
		ReplaceAttr: func(_ []string, attr slog.Attr) slog.Attr {
			if attr.Key == slog.TimeKey {
				return slog.Attr{}
			}
			return attr
		},
	}))
}

// want checks what was logged since the last call.
func (l *log) want(t *testing.T, lines string) {
	t.Helper()
	if got := l.take(); got != lines {
		t.Errorf("it logged:\n%swant:\n%s", got, lines)
	}
}

func warning(reason string) string {
	return fmt.Sprintf("level=WARN msg=%q reason=%q\n",
		"the switches cannot be read, so the last ones hold", reason)
}

// place returns the path of a file that is not there yet. No log and no error may say it.
func place(t *testing.T) string {
	t.Helper()
	folder := filepath.Join(t.TempDir(), "planted")
	if err := os.Mkdir(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(folder, "switches.json")
}

// put replaces what is at path with a file.
func put(t *testing.T, path, content string) {
	t.Helper()
	remove(t, path)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func remove(t *testing.T, path string) {
	t.Helper()
	if err := os.RemoveAll(path); err != nil {
		t.Fatal(err)
	}
}

// open opens the switches at path until the test ends.
func open(t *testing.T, path string) (*switches.File, *log) {
	t.Helper()
	logs := new(log)
	file, err := switches.Open(path, logs.logger())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(file.Close)
	return file, logs
}

// readAgain waits until the file was read once more.
func readAgain() {
	time.Sleep(10 * time.Second)
	synctest.Wait()
}

// want checks the answers of a file. Dana, who asks to change something, is not blocked.
func want(t *testing.T, file *switches.File, changes, a, b bool) {
	t.Helper()
	if file.Changes() != changes || file.Serves(orgA) != a || file.Serves(orgB) != b {
		t.Errorf("changes %t, A %t and B %t, want %t, %t and %t", file.Changes(),
			file.Serves(orgA), file.Serves(orgB), changes, a, b)
	}
	mayA, mayB := file.MayChange(orgA, "dana", uuid.Nil()), file.MayChange(orgB, "dana", uuid.Nil())
	if mayA != (changes && a) || mayB != (changes && b) {
		t.Errorf("Dana may change something in A: %t, and in B: %t", mayA, mayB)
	}
}

func TestOpen(t *testing.T) {
	for name, tt := range map[string]struct {
		content       string
		changes, a, b bool
		logged        string
	}{
		"one organization": {
			onlyA, true, true, false, "changes=true organizations=1 every_organization=false",
		},
		"two, as other programs write them": {
			"\n{\"organizations\":[\"" + strings.ToUpper(idB) + "\",\n\"" + idA +
				"\"],\"changes\":false}\n",
			false, true, true, "changes=false organizations=2 every_organization=false",
		},
		"everybody": {
			`{"changes": false, "organizations": ["*"]}`,
			false, true, true, "changes=false organizations=0 every_organization=true",
		},
		"nobody": {
			`{"changes": true, "organizations": []}`,
			true, false, false, "changes=true organizations=0 every_organization=false",
		},
		"the largest file": {
			onlyA + strings.Repeat(" ", maxSize-len(onlyA)),
			true, true, false, "changes=true organizations=1 every_organization=false",
		},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				path := place(t)
				put(t, path, tt.content)
				file, logs := open(t, path)
				want(t, file, tt.changes, tt.a, tt.b)
				logs.want(t, `level=INFO msg="the switches are set" `+tt.logged+"\n")
			})
		})
	}
}

// The reasons for which a file is wrong.
const (
	notTheFields = `it is not a JSON object with exactly the fields "changes", which is true or` +
		` false, and "organizations", which is a list of texts`
	notTheIDs  = `"organizations" is neither a list of ids nor "*" alone`
	tooLarge   = "it is larger than 64 KiB"
	notBlocked = `"blocked" is not a JSON object with no other fields than "organizations", which` +
		` is a list of ids, and "members", which is a list of texts that are neither empty nor` +
		` "*" and have no white space around them`
)

// wrong has the content of each file that is wrong, and why it is.
var wrong = map[string]struct{ content, reason string }{
	"empty":            {"", notTheFields},
	"not JSON":         {"planted", notTheFields},
	"cut off":          {onlyA[:len(onlyA)-1], notTheFields},
	"null":             {"null", notTheFields},
	"a list":           {"[" + onlyA + "]", notTheFields},
	"no changes":       {`{"organizations": ["` + idA + `"]}`, notTheFields},
	"no organizations": {`{"changes": true}`, notTheFields},
	"changes null": {
		`{"changes": null, "organizations": ["` + idA + `"]}`, notTheFields,
	},
	"organizations null": {`{"changes": true, "organizations": null}`, notTheFields},
	"changes as a text": {
		`{"changes": "planted", "organizations": ["` + idA + `"]}`, notTheFields,
	},
	"organizations as a text": {`{"changes": true, "organizations": "*"}`, notTheFields},
	"a field too many": {
		`{"changes": true, "organizations": ["*"], "planted": 1}`, notTheFields,
	},
	"changes twice": {
		`{"changes": false, "organizations": ["*"], "changes": true}`, notTheFields,
	},
	"organizations twice": {
		`{"organizations": [], "changes": true, "organizations": ["*"]}`, notTheFields,
	},
	"a field in another case": {`{"Changes": true, "organizations": ["*"]}`, notTheFields},
	"another object after it": {onlyA + onlyA, notTheFields},
	"something else after it": {onlyA + " planted", notTheFields},
	"an id that is none":      {`{"changes": true, "organizations": ["planted"]}`, notTheIDs},
	"an id that is null":      {`{"changes": true, "organizations": [null]}`, notTheIDs},
	"everybody and an id": {
		`{"changes": true, "organizations": ["*", "` + idA + `"]}`,
		notTheIDs,
	},
	"everybody twice":            {`{"changes": true, "organizations": ["*", "*"]}`, notTheIDs},
	"one byte more than allowed": {onlyA + strings.Repeat(" ", maxSize+1-len(onlyA)), tooLarge},
	"a wrong id after a right one": {
		`{"changes": true, "organizations": ["` + idA + `", "planted"]}`, notTheIDs,
	},
	"the nil UUID": {
		`{"changes": true, "organizations": ["00000000-0000-0000-0000-000000000000"]}`, notTheIDs,
	},
	"blocked null":                       {blocking(`null`), notBlocked},
	"blocked as a text":                  {blocking(`"planted"`), notBlocked},
	"blocked as a list":                  {blocking(`["planted"]`), notBlocked},
	"another field in blocked":           {blocking(`{"planted": []}`), notBlocked},
	"a field of blocked in another case": {blocking(`{"Members": ["planted"]}`), notBlocked},
	"blocked organizations null":         {blocking(`{"organizations": null}`), notBlocked},
	"blocked organizations as a text": {
		blocking(`{"organizations": "` + idA + `"}`),
		notBlocked,
	},
	"every organization blocked": {blocking(`{"organizations": ["*"]}`), notBlocked},
	"a blocked id that is none":  {blocking(`{"organizations": ["planted"]}`), notBlocked},
	"a blocked id that is null":  {blocking(`{"organizations": [null]}`), notBlocked},
	"the nil UUID blocked": {
		blocking(`{"organizations": ["00000000-0000-0000-0000-000000000000"]}`), notBlocked,
	},
	"a wrong blocked id after a right one": {
		blocking(`{"organizations": ["` + idA + `", "planted"]}`), notBlocked,
	},
	"blocked members null":           {blocking(`{"members": null}`), notBlocked},
	"blocked members as a text":      {blocking(`{"members": "planted"}`), notBlocked},
	"every member blocked":           {blocking(`{"members": ["*"]}`), notBlocked},
	"a blocked member without an id": {blocking(`{"members": ["planted", ""]}`), notBlocked},
	"a blocked member that is null":  {blocking(`{"members": [null]}`), notBlocked},
	"a blocked member as a number":   {blocking(`{"members": [1]}`), notBlocked},
	"white space before a member":    {blocking(`{"members": [" planted"]}`), notBlocked},
	"white space after a member":     {blocking(`{"members": ["planted\n"]}`), notBlocked},
	"blocked members twice": {
		blocking(`{"members": ["planted"], "members": []}`), notTheFields,
	},
	"blocked twice": {
		`{"blocked": {}, "changes": true, "organizations": ["*"], "blocked": {}}`, notTheFields,
	},
	"blocked in another case": {
		`{"changes": true, "organizations": ["*"], "Blocked": {}}`, notTheFields,
	},
}

// blocking returns a file that is right without its field blocked.
func blocking(blocked string) string {
	return `{"changes": true, "organizations": ["*"], "blocked": ` + blocked + `}`
}

// eachWrong runs test in a bubble for each way in which there is no right file at a path. The
// function that it gets puts that there.
func eachWrong(
	t *testing.T, test func(t *testing.T, putWrong func(t *testing.T, path string), reason string),
) {
	t.Helper()
	run := func(name, reason string, putWrong func(*testing.T, string)) {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) { test(t, putWrong, reason) })
		})
	}
	for name, tt := range wrong {
		run(name, tt.reason, func(t *testing.T, path string) {
			t.Helper()
			put(t, path, tt.content)
		})
	}
	run("missing", "no such file or directory", remove)
	run("a folder", "is a directory", func(t *testing.T, path string) {
		t.Helper()
		remove(t, path)
		if err := os.Mkdir(path, 0o700); err != nil {
			t.Fatal(err)
		}
	})
}

func TestOpenRefusesAWrongFile(t *testing.T) {
	eachWrong(t, func(t *testing.T, putWrong func(*testing.T, string), reason string) {
		path := place(t)
		putWrong(t, path)
		logs := new(log)
		file, err := switches.Open(path, logs.logger())
		// The whole text is compared, so it has nothing of the content or the path.
		if err == nil {
			file.Close()
			t.Fatal("it is taken")
		}
		if file != nil || err.Error() != reason {
			t.Errorf("the error is %v, want %s", err, reason)
		}
		logs.want(t, "")
	})
}

func TestTheLastOnesHoldWhileTheFileIsWrong(t *testing.T) {
	eachWrong(t, func(t *testing.T, putWrong func(*testing.T, string), reason string) {
		path := place(t)
		put(t, path, onlyA)
		file, logs := open(t, path)
		logs.want(t, setA)

		putWrong(t, path)
		for range 3 {
			readAgain()
			want(t, file, true, true, false)
		}
		logs.want(t, warning(reason))

		// The same file is worth a line now, as it says that the problem is over.
		put(t, path, onlyA)
		readAgain()
		readAgain()
		want(t, file, true, true, false)
		logs.want(t, setA)

		putWrong(t, path)
		readAgain()
		put(t, path, `{"changes": false, "organizations": ["`+idB+`"]}`)
		readAgain()
		want(t, file, false, false, true)
		logs.want(t, warning(reason)+strings.Replace(setA, "changes=true", "changes=false", 1))
	})
}

// TestEachWrongEditIsLogged has edits that are wrong for the same reason. Whoever corrects a file
// has to see that the correction is wrong too.
func TestEachWrongEditIsLogged(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		path := place(t)
		put(t, path, onlyA)
		_, logs := open(t, path)
		logs.want(t, setA)
		for _, content := range []string{"", "planted", `{"changes": true}`} {
			put(t, path, content)
			readAgain()
			readAgain()
			logs.want(t, warning(notTheFields))
		}
	})
}

func TestEachNewReasonIsLogged(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		path := place(t)
		put(t, path, onlyA)
		_, logs := open(t, path)
		put(t, path, "")
		readAgain()
		remove(t, path)
		readAgain()
		readAgain()
		put(t, path, "")
		readAgain()
		logs.want(t, setA+warning(notTheFields)+warning("no such file or directory")+
			warning(notTheFields))
	})
}

func TestTheFileIsReadEvery10Seconds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		path := place(t)
		put(t, path, onlyA)
		file, logs := open(t, path)
		logs.want(t, setA)
		for range 3 {
			put(t, path, `{"changes": false, "organizations": ["*"]}`)
			time.Sleep(10*time.Second - time.Nanosecond)
			synctest.Wait()
			want(t, file, true, true, false)
			time.Sleep(time.Nanosecond)
			synctest.Wait()
			want(t, file, false, true, true)
			logs.want(t, `level=INFO msg="the switches are set" changes=false organizations=0`+
				" every_organization=true\n")
			put(t, path, onlyA)
			readAgain()
			want(t, file, true, true, false)
			logs.want(t, setA)
		}
	})
}

// TestOnlyWhatChangesIsLogged writes the same switches in other ways, and then changes one thing at
// a time.
func TestOnlyWhatChangesIsLogged(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		path := place(t)
		put(t, path, `{"changes": true, "organizations": ["`+idA+`", "`+idB+`"]}`)
		_, logs := open(t, path)
		logs.take()
		put(t, path, `{"organizations":["`+idB+`","`+idA+`"],"changes":true}`)
		readAgain()
		logs.want(t, "")

		for _, tt := range []struct{ content, logged string }{
			{
				`{"changes": false, "organizations": ["` + idA + `", "` + idB + `"]}`,
				"changes=false organizations=2 every_organization=false",
			},
			{
				`{"changes": false, "organizations": ["` + idA + `"]}`,
				"changes=false organizations=1 every_organization=false",
			},
			{
				`{"changes": false, "organizations": ["` + idB + `"]}`,
				"changes=false organizations=1 every_organization=false",
			},
			{
				`{"changes": false, "organizations": []}`,
				"changes=false organizations=0 every_organization=false",
			},
			{
				`{"changes": false, "organizations": ["*"]}`,
				"changes=false organizations=0 every_organization=true",
			},
		} {
			put(t, path, tt.content)
			readAgain()
			readAgain()
			logs.want(t, `level=INFO msg="the switches are set" `+tt.logged+"\n")
		}
	})
}

// TestBlocked has organizations and members that are blocked, whatever the list of organizations
// says. Each edit counts without a restart, and the log has how many are blocked and not who.
func TestBlocked(t *testing.T) {
	const eve = "google-oauth2|105"
	file := func(organizations, blocked string) string {
		return `{"changes": true, "organizations": [` + organizations + `], "blocked": ` +
			blocked + `}`
	}
	const a, b = `"` + idA + `"`, `"` + idB + `"`
	synctest.Test(t, func(t *testing.T) {
		path := place(t)
		put(t, path, file(`"*"`, `{"organizations": [`+a+`], "members": ["`+eve+`"]}`))
		opened, logs := open(t, path)
		for i, tt := range []struct {
			content   string // or empty for the file that was opened
			a, b, eve bool   // whether A and B are served, and Eve is blocked
			// logged has the numbers and the bool of the log line in their order.
			logged []any
		}{
			{
				"", false, true, true,
				[]any{0, true, 1, 1, 0},
			},
			{
				file(a+", "+b, `{"organizations": [`+a+`]}`), false, true, false,
				[]any{2, false, 1, 0, 0},
			},
			{
				file(a, `{"organizations": [`+a+`]}`), false, false, false,
				[]any{1, false, 1, 0, 0},
			},
			{
				file(a, `{"organizations": [`+b+`]}`), true, false, false,
				[]any{1, false, 1, 0, 0},
			},
			{ // An id is read as in the other list.
				file(`"*"`, `{"organizations": ["`+
					strings.ToUpper(strings.ReplaceAll(idA, "-", ""))+`"]}`), false, true, false,
				[]any{0, true, 1, 0, 0},
			},
			{
				file(a, `{"members": ["`+eve+`"]}`), true, false, true,
				[]any{1, false, 0, 1, 0},
			},
			{
				file(a, `{"members": ["another"]}`), true, false, false,
				[]any{1, false, 0, 1, 0},
			},
			{ // One id in two spellings, and one that is the sub of a token.
				file(a, `{"members": [`+a+`, "`+strings.ToUpper(idA)+`", `+b+`, "`+eve+`"]}`),
				true, false, true,
				[]any{1, false, 0, 4, 2},
			},
			// An id with a typing mistake is taken for the sub of a token.
			{
				file(a, `{"members": ["`+idA[1:]+`"]}`), true, false, false,
				[]any{1, false, 0, 1, 0},
			},
			{
				file(a, `{"members": ["`+idA+"\u200b"+`", `+b+`]}`), true, false, false,
				[]any{1, false, 0, 2, 1},
			},
			{ // The nil UUID is the id of nobody.
				file(a, `{"members": ["`+uuid.Nil().String()+`"]}`), true, false, false,
				[]any{1, false, 0, 1, 0},
			},
			{
				file(a, `{"organizations": [], "members": []}`), true, false, false,
				[]any{1, false, 0, 0, 0},
			},
		} {
			if tt.content != "" {
				put(t, path, tt.content)
				readAgain()
				readAgain()
			}
			want(t, opened, true, tt.a, tt.b)
			if got := opened.Blocks(eve, uuid.Nil()); got != tt.eve {
				t.Errorf("file %d: Eve is blocked: %t, want %t", i, got, tt.eve)
			}
			logs.want(t, fmt.Sprintf(`level=INFO msg="the switches are set" changes=true`+
				" organizations=%d every_organization=%t blocked_organizations=%d"+
				" blocked_members=%d blocked_member_ids=%d\n", tt.logged...))
		}
		// These say the same in other words.
		for _, content := range []string{file(a, `{}`), onlyA} {
			put(t, path, content)
			readAgain()
			want(t, opened, true, true, false)
			logs.want(t, "")
		}
	})
}

// TestAMemberIsBlockedToTheLetter has the ids of other members, who are not blocked.
func TestAMemberIsBlockedToTheLetter(t *testing.T) {
	path := place(t)
	put(t, path, blocking(`{"members": ["auth0|Eve", "auth0|eve2"]}`))
	file, _ := open(t, path)
	for member, want := range map[string]bool{
		"auth0|Eve": true, "auth0|eve2": true, "auth0|eve": false, "auth0|EVE": false,
		"auth0|Eve2": false, "auth0|": false, "Eve": false, "auth0|Eve ": false, "": false,
	} {
		if got := file.Blocks(member, uuid.Nil()); got != want {
			t.Errorf("%q is blocked: %t, want %t", member, got, want)
		}
		if may := file.MayChange(orgA, member, uuid.Nil()); may == want {
			t.Errorf("%q may change something: %t", member, may)
		}
	}
}

// TestAMemberIsBlockedByTheirID has edits that name members by their ids at Permit. These are
// compared as UUIDs, and a login to the letter, also when it is a UUID.
func TestAMemberIsBlockedByTheirID(t *testing.T) {
	a, b := uuid.MustParse(idA), uuid.MustParse(idB)
	upper, short := strings.ToUpper(idA), strings.ReplaceAll(idA, "-", "")
	synctest.Test(t, func(t *testing.T) {
		path := place(t)
		put(t, path, blocking(`{}`))
		file, _ := open(t, path)
		for _, tt := range []struct {
			entries string
			login   string
			id      uuid.UUID
			want    bool
		}{
			{idA, "eve", a, true},
			{idA, "eve", b, false},
			{idA, "eve", uuid.Nil(), false},
			{upper, "eve", a, true},
			{short, "eve", a, true},
			{idB + `", "` + upper, "eve", a, true},
			{"eve", "eve", b, true},
			{"eve", "dana", a, false},
			{"eve", "", uuid.Nil(), false},
			// One entry can be both, as the sub of some providers is a UUID.
			{idA, idA, b, true},
			{idA, idA, uuid.Nil(), true},
			{upper, idA, b, false},
			{short, idA, b, false},
			{upper, upper, b, true},
			// The nil UUID stands for an id that is not known.
			{uuid.Nil().String(), "eve", uuid.Nil(), false},
			{idA, "eve", a, true},
		} {
			put(t, path, blocking(`{"members": ["`+tt.entries+`"]}`))
			readAgain()
			if got := file.Blocks(tt.login, tt.id); got != tt.want {
				t.Errorf("with %q, %q with the id %v is blocked: %t, want %t",
					tt.entries, tt.login, tt.id, got, tt.want)
			}
			if may := file.MayChange(orgA, tt.login, tt.id); may == tt.want {
				t.Errorf("with %q, %q with the id %v may change something: %t",
					tt.entries, tt.login, tt.id, may)
			}
		}
	})
}

// TestNobodyIsUnblockedByClose has a member who is blocked while the server ends.
func TestNobodyIsUnblockedByClose(t *testing.T) {
	path := place(t)
	put(t, path, blocking(`{"members": ["eve", "`+idA+`"]}`))
	file, err := switches.Open(path, new(log).logger())
	if err != nil {
		t.Fatal(err)
	}
	file.Close()
	for _, who := range []struct {
		login string
		id    uuid.UUID
		want  bool
	}{
		{"eve", uuid.Nil(), true},
		{"another login", uuid.MustParse(idA), true},
		{"dana", uuid.MustParse(idB), false},
	} {
		if got := file.Blocks(who.login, who.id); got != who.want {
			t.Errorf("%q with the id %v is blocked: %t", who.login, who.id, got)
		}
	}
	want(t, file, false, false, false)
}

// TestAConfigMapOfKubernetes has the links that Kubernetes makes for a mounted ConfigMap. An update
// is a new folder, to which the link ..data then leads. Here all files have one size and one time.
func TestAConfigMapOfKubernetes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		mount := filepath.Dir(place(t))
		written := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
		update := func(folder, id string) {
			t.Helper()
			path := filepath.Join(mount, folder, "switches.json")
			for _, err := range []error{
				os.Mkdir(filepath.Dir(path), 0o700),
				os.WriteFile(path, []byte(`{"changes": true, "organizations": ["`+id+`"]}`), 0o600),
				os.Chtimes(path, written, written),
				os.Symlink(folder, filepath.Join(mount, "..data_tmp")),
				os.Rename(filepath.Join(mount, "..data_tmp"), filepath.Join(mount, "..data")),
			} {
				if err != nil {
					t.Fatal(err)
				}
			}
		}
		update("..2026_12_28_12_00_00.1", idA)
		path := filepath.Join(mount, "switches.json")
		if err := os.Symlink(filepath.Join("..data", "switches.json"), path); err != nil {
			t.Fatal(err)
		}
		file, logs := open(t, path)
		want(t, file, true, true, false)

		update("..2026_12_28_12_00_00.2", idB)
		remove(t, filepath.Join(mount, "..2026_12_28_12_00_00.1"))
		readAgain()
		want(t, file, true, false, true)

		// The ConfigMap is gone for a while.
		remove(t, filepath.Join(mount, "..data"))
		readAgain()
		want(t, file, true, false, true)
		update("..2026_12_28_12_00_00.3", idA)
		readAgain()
		want(t, file, true, true, false)
		logs.want(t, setA+setA+warning("no such file or directory")+setA)
	})
}

// TestNoAnswerMixesTwoFiles has callers who ask without a pause whether Dana may change something,
// while the file changes. Each file forbids it for another reason than the others, so that only a
// mix of two of them allows it.
func TestNoAnswerMixesTwoFiles(t *testing.T) {
	type file struct {
		text  string
		holds func(*switches.File) bool
	}
	files := []file{
		{
			`{"changes": false, "organizations": ["*"]}`,
			func(f *switches.File) bool { return !f.Changes() },
		},
		{
			`{"changes": true, "organizations": ["` + idB + `"]}`,
			func(f *switches.File) bool { return !f.Serves(orgA) },
		},
		{
			`{"changes": true, "organizations": ["*"], "blocked": {"members": ["dana"]}}`,
			func(f *switches.File) bool { return f.Blocks("dana", uuid.Nil()) },
		},
	}
	synctest.Test(t, func(t *testing.T) {
		path := place(t)
		put(t, path, files[0].text)
		opened, _ := open(t, path)
		// In each round every file takes the place of every other one.
		for range 5 {
			for _, next := range []int{1, 0, 2, 1, 2, 0} {
				put(t, path, files[next].text)
				var wg sync.WaitGroup
				for range 8 {
					wg.Go(func() {
						time.Sleep(10 * time.Second) // Until the moment in which it is read.
						for !files[next].holds(opened) {
							for range 100 {
								if opened.MayChange(orgA, "dana", uuid.Nil()) {
									t.Error("an answer is of no file")
									return
								}
							}
						}
					})
				}
				wg.Wait()
			}
		}
	})
}

// TestAnswersWhileTheFileChanges has callers who ask at the moment in which the file is read. Each
// file lists one organization that all of them list, and one of its own.
func TestAnswersWhileTheFileChanges(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		path := place(t)
		own := make([]uuid.UUID, 10)
		for i := range own {
			own[i] = uuid.New()
		}
		write := func(i int) {
			put(t, path, fmt.Sprintf(`{"changes": %t, "organizations": [%q, %q]}`,
				i%2 == 0, idA, own[i]))
		}
		write(0)
		file, _ := open(t, path)

		var wg sync.WaitGroup
		for range 200 {
			wg.Go(func() {
				newest := 0
				for range len(own) - 1 {
					time.Sleep(10 * time.Second)
					for range 20 {
						if !file.Serves(orgA) || file.Serves(orgB) {
							t.Error("an answer is of no file")
							return
						}
						for i, id := range own {
							if !file.Serves(id) {
								continue
							}
							// The file before is over once a newer one was seen.
							if i < newest {
								t.Errorf("file %d answers after file %d", i, newest)
								return
							}
							newest = i
						}
					}
				}
			})
		}
		for i := 1; i < len(own); i++ {
			time.Sleep(5 * time.Second)
			write(i)
			time.Sleep(5 * time.Second)
			synctest.Wait()
			if !file.Serves(own[i]) || file.Serves(own[i-1]) || file.Changes() != (i%2 == 0) {
				t.Errorf("file %d does not hold after it was read", i)
			}
		}
		wg.Wait()
	})
}

// slowLog is a log that takes a second for each line.
type slowLog struct{ log }

func (l *slowLog) Write(line []byte) (int, error) {
	time.Sleep(time.Second)
	return l.log.Write(line)
}

// TestClose closes the switches while the file is being read. The bubble fails the test when the
// goroutine that reads is left.
func TestClose(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		path := place(t)
		put(t, path, onlyA)
		logs := new(slowLog)
		file, err := switches.Open(path, slog.New(slog.NewTextHandler(logs, nil)))
		if err != nil {
			t.Fatal(err)
		}
		remove(t, path)
		readAgain()
		if strings.Contains(logs.take(), "WARN") {
			t.Fatal("the log is not slow, so nothing is under way")
		}
		file.Close()
		if !strings.Contains(logs.take(), "WARN") {
			t.Error("Close does not wait until the reading has ended")
		}
		// Nobody could turn anything off any more.
		put(t, path, onlyA)
		readAgain()
		want(t, file, false, false, false)
	})
}

// TestALargeFileIsNotReadWhole measures the memory that a file of 16 MiB takes.
func TestALargeFileIsNotReadWhole(t *testing.T) {
	path := place(t)
	put(t, path, "")
	if err := os.Truncate(path, 16<<20); err != nil {
		t.Fatal(err)
	}
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	_, err := switches.Open(path, new(log).logger())
	runtime.ReadMemStats(&after)
	if err == nil || err.Error() != tooLarge {
		t.Errorf("the error is %v", err)
	}
	if took := after.TotalAlloc - before.TotalAlloc; took > 1<<20 {
		t.Errorf("reading it took %d bytes of memory", took)
	}
}
