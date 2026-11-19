package knowledge

import "testing"

func TestPickReusableModel(t *testing.T) {
	cases := []struct {
		name string
		in   []modelCandidate
		want string
	}{
		{"none", nil, ""},
		{"newest deployed copy wins, numerically", []modelCandidate{
			{"v9", "DEPLOYED", "9"}, {"v10", "DEPLOYED", "10"}, {"v2", "DEPLOYED", "2"},
		}, "v10"},
		{"deployed beats a newer registered copy", []modelCandidate{
			{"dep", "DEPLOYED", "3"}, {"reg", "REGISTERED", "7"},
		}, "dep"},
		{"registered is reused when nothing is deployed", []modelCandidate{
			{"reg", "REGISTERED", "4"}, {"failed", "DEPLOY_FAILED", "5"},
		}, "reg"},
		{"failed copies are never reused", []modelCandidate{
			{"failed", "DEPLOY_FAILED", "11"}, {"undeployed", "UNDEPLOYED", "1"},
		}, ""},
	}
	for _, c := range cases {
		if got := pickReusableModel(c.in); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}
