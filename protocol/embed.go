// Package protocol pins the configured protocol bytes in each measurement binary.
package protocol

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"fmt"
)

//go:embed protocol.json protocol.md
var files embed.FS

const JSONDigest = "3693fc5876f8b883d2a412fe72b00fb8cf6e4af4f6bf75790cf3875a32dd80c0"
const MarkdownDigest = "cc7d5ea184ce5794de58972430eb4128143f7825cf47b2aaab50a682c2543ef4"

func Validate() error {
	for name, want := range map[string]string{"protocol.json": JSONDigest, "protocol.md": MarkdownDigest} {
		data, err := files.ReadFile(name)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(data)
		if hex.EncodeToString(sum[:]) != want {
			return fmt.Errorf("pinned protocol content changed: %s", name)
		}
	}
	return nil
}
