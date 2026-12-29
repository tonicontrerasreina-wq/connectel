package main

import "testing"

func TestEpicCodeFromPage(t *testing.T) {
	const code = "0123456789abcdef0123456789abcdef"
	for page, want := range map[string]string{
		`{"redirectUrl":"com.epicgames.launcher://authorized?code=` + code + `","authorizationCode":"` + code + `","sid":null}`: code,
		"{\n  \"authorizationCode\": \"" + code + "\"\n}":                                                                       code,
		`{"redirectUrl":"https://www.epicgames.com","authorizationCode":null,"sid":null}`:                                       "",
		"": "",
	} {
		if got := epicCodeFromPage(page); got != want {
			t.Errorf("epicCodeFromPage(%q) = %q, want %q", page, got, want)
		}
	}
}
