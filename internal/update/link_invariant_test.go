package update

import (
	"context"
	"crypto/ed25519"
	"io"
	_ "unsafe" // go:linkname：直接调用 mygo 的真实实现（不复制算法）

	"github.com/egoist/mygo"
)

// mygoCompare 是 mygo 判定“是否更新”的版本比较（internal/update/update.go:115）。
//
//go:linkname mygoCompare github.com/egoist/mygo/internal/update.Compare
func mygoCompare(a, b string) int

// mygoCheckUpdate 是 mygo.Updater.Check 的实际实现（updater.go:187）。
//
//go:linkname mygoCheckUpdate github.com/egoist/mygo.checkUpdate
func mygoCheckUpdate(ctx context.Context, src mygo.UpdateSource, key, current string, pre bool) (*mygo.Update, error)

// mygoDownload 是 Install 下载并验签的那一步（updater.go:349）；第二个参数在 mygo 中是
// update.Getter（同签名的具名函数类型，ABI 相同）。
//
//go:linkname mygoDownload github.com/egoist/mygo.download
func mygoDownload(ctx context.Context, get func(ctx context.Context, url string) (io.ReadCloser, error), url string, size int64, signature string, pub ed25519.PublicKey, path string, progress func(downloaded, total int64)) error
