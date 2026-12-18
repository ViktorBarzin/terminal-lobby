package t3client

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// members.everyone-with-t3: the people who can be messaged are the OS users
// dispatch.json routes to a T3 port. Keys are host labels, not users.
func TestServerUsers(t *testing.T) {
	cases := []struct {
		name, body string
		want       []string
		ok         bool
	}{
		{"live file", `{"vanka7aflamee":{"guests":["vbarzin"],"host":"t3-ivanpetrov","os_user":"ivanpetrov","port":3776},"vbarzin":{"host":"t3","os_user":"wizard","port":3773}}`,
			[]string{"ivanpetrov", "wizard"}, true},
		{"duplicates, bad ports and bad names dropped", `{"a":{"os_user":"emo","port":3774},"b":{"os_user":"emo","port":3775},"c":{"os_user":"zed","port":0},"d":{"os_user":"x","port":70000},"e":{"os_user":"../etc","port":3777},"f":{"port":3778}}`,
			[]string{"emo"}, true},
		{"empty", `{}`, []string{}, true},
		{"not json", `nope`, nil, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "dispatch.json"), []byte(c.body), 0o644); err != nil {
				t.Fatal(err)
			}
			got, err := ServerUsers(dir)
			if (err == nil) != c.ok {
				t.Fatalf("err = %v, want ok=%v", err, c.ok)
			}
			if c.ok && !reflect.DeepEqual(got, c.want) {
				t.Fatalf("got %q, want %q", got, c.want)
			}
		})
	}
	if _, err := ServerUsers(t.TempDir()); err == nil {
		t.Fatal("a missing dispatch.json was not an error")
	}
}
