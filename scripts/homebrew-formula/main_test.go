package main

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const checksums = `456a46ee8a62c2aae5515479a2f0f1fffb5ce7061f2e9246ec2724786d2351a2  mw_0.5.0_darwin_amd64.tar.gz
0e953c9e1e49fa7fae8e27860d9593a8d6b46d0d5e13861ef0fdc874ef69091e  mw_0.5.0_darwin_arm64.tar.gz
1fb7eebe22902b2b166ce586bad750e563f01961583b292a4a45d7132010e275  mw_0.5.0_linux_amd64.tar.gz
19567b6abfbdb89e81f67e8083a9f927975eaf2bf68d36bdc976094c5db555ab  mw_0.5.0_linux_arm64.tar.gz
4a7ce35694c5871277a9dbad6f24e91f8a8eabd5b8c4f08f98381aba2fc26a77  mw_0.5.0_windows_amd64.zip
`

func TestWrite(t *testing.T) {
	var b strings.Builder
	require.NoError(t, write(&b, "0.5.0", strings.NewReader(checksums)))
	out := b.String()
	assert.Contains(t, out, `version "0.5.0"`)
	assert.Contains(t, out, "    on_arm do\n      url \"https://github.com/mwcli/mwcli/releases/download/v0.5.0/mw_0.5.0_darwin_arm64.tar.gz\"\n      sha256 \"0e953c9e1e49fa7fae8e27860d9593a8d6b46d0d5e13861ef0fdc874ef69091e\"\n")
	assert.Contains(t, out, "mw_0.5.0_linux_amd64.tar.gz\"\n      sha256 \"1fb7eebe22902b2b166ce586bad750e563f01961583b292a4a45d7132010e275\"\n")
	assert.NotContains(t, out, "windows")
}

func TestWriteErrors(t *testing.T) {
	cases := []struct{ version, checksums, err string }{
		{"0.5.1", checksums, "no SHA-256 for mw_0.5.1_darwin_arm64.tar.gz"},
		{"0.5.0", strings.ReplaceAll(checksums, "19567b6a", "zz"), "no SHA-256 for mw_0.5.0_linux_arm64.tar.gz"},
		{"0.5.0-rc.1", checksums, "not a final version"},
		{"v0.5.0", checksums, "not a final version"},
		{"0.5", checksums, "not a final version"},
	}
	for _, c := range cases {
		err := write(&strings.Builder{}, c.version, strings.NewReader(c.checksums))
		assert.ErrorContains(t, err, c.err, c.version)
	}
}
