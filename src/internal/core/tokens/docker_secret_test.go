package tokens

import "testing"

func TestDockerHoldsSecret(t *testing.T) {
	for body, want := range map[string]bool{
		`{}`: false,
		`{"auths":{},"credsStore":"osxkeychain","currentContext":"orbstack"}`: false,
		`{"auths":{"https://index.docker.io/v1/":{}},"credsStore":"desktop"}`: false,
		`{"HttpHeaders":{},"proxies":{}}`:                                     false,
		`{"auths":{"ghcr.io":{"auth":"x"}}}`:                                  true,
		`{"Auths":{"ghcr.io":{"identitytoken":"x"}}}`:                         true,
		`{"auths":{"ghcr.io":"x"}}`:                                           true,
		`{"auths":["x"]}`:                                                     true,
		`{"HttpHeaders":{"Authorization":"x"}}`:                               true,
		`{"proxies":{"default":{"httpProxy":"http://proxy.example"}}}`:        true,
		`[]`:       true,
		`not json`: true,
		``:         true,
	} {
		if got := DockerHoldsSecret(body); got != want {
			t.Errorf("DockerHoldsSecret(%s) = %v, want %v", body, got, want)
		}
	}
}
