// JNI bridge. The Java side owns one end of a socket pair, the Go transport
// owns the other. Only encrypted frames cross it after the peer handshake.
package main

/*
#include <jni.h>
#include <stdlib.h>
static inline jbyteArray bytesToJava(JNIEnv *env, void *p, int n) {
 jbyteArray b = (*env)->NewByteArray(env,n);
 if(b) (*env)->SetByteArrayRegion(env,b,0,n,(jbyte*)p);
 return b;
}
static inline int size(JNIEnv *env,jbyteArray b) { return (*env)->GetArrayLength(env,b); }
static inline void readJava(JNIEnv *env,jbyteArray b,void *p,int n) {
 (*env)->GetByteArrayRegion(env,b,0,n,(jbyte*)p);
}
*/
import "C"
import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/url"
	"os"
	"syscall"
	"time"
	"unsafe"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/identity"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh/relay"
)

type request struct {
	Signal, Relay, ID, Name, Target string
	Pub, Seed                       []byte
	Secrets                         [][]byte
	// Direct asks for a punched path only, never a relay.
	Direct bool
}

func run(req request) (any, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
	defer cancel()
	if req.Signal != "" {
		u, err := url.Parse(req.Signal)
		if err != nil || u.Scheme != "wss" || u.Hostname() == "" || u.User != nil {
			return nil, errors.New("信令地址无效")
		}
	}
	if req.Secrets != nil {
		if len(req.Seed) != ed25519.SeedSize {
			return nil, errors.New("设备身份无效")
		}
		m := mesh.Manager{Identity: &identity.Identity{ID: req.ID}, PrivateKey: ed25519.NewKeyFromSeed(req.Seed)}
		devices := map[string]mesh.GroupDevice{}
		var last error
		for _, secret := range req.Secrets {
			if len(secret) != 32 {
				continue
			}
			list, err := m.ControllerGroup(ctx, req.Signal, secret)
			if err != nil {
				last = err
				continue
			}
			for _, d := range list {
				devices[d.DeviceID] = d
			}
		}
		if len(devices) == 0 && last != nil {
			return nil, last
		}
		return map[string]any{"devices": devices}, nil
	}
	if len(req.Pub) != ed25519.PublicKeySize {
		return nil, errors.New("电脑公钥无效")
	}
	var conn net.Conn
	var transport string
	var err error
	if req.Signal != "" && req.Direct {
		conn, transport, err = mesh.DialControllerPunched(ctx, req.Signal, req.Pub)
	} else if req.Signal != "" {
		conn, transport, err = mesh.DialControllerOutside(ctx, req.Signal, req.Pub)
	}
	if conn == nil && req.Relay != "" && !req.Direct {
		conn, err = relay.Dial(ctx, req.Relay, req.ID, req.Name, req.Target)
		transport = "relay"
	}
	if err != nil {
		return nil, err
	}
	if conn == nil {
		return nil, errors.New("电脑未启用跨网连接")
	}
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM|syscall.SOCK_CLOEXEC, 0)
	if err != nil {
		conn.Close()
		return nil, err
	}
	file := os.NewFile(uintptr(fds[0]), "mobile")
	local, err := net.FileConn(file)
	file.Close()
	if err != nil {
		syscall.Close(fds[1])
		conn.Close()
		return nil, err
	}
	pump := func(dst, src net.Conn) { io.Copy(dst, src); dst.Close(); src.Close() }
	go pump(local, conn)
	go pump(conn, local)
	return map[string]any{"fd": fds[1], "transport": transport}, nil
}

//export Java_cloud_precinct_alcovego_Mesh_invoke
func Java_cloud_precinct_alcovego_Mesh_invoke(env *C.JNIEnv, cls C.jclass, raw C.jbyteArray) C.jbyteArray {
	var req request
	var res any
	n := C.size(env, raw)
	if n <= 0 || n > 1<<20 {
		return 0
	}
	b := make([]byte, int(n))
	C.readJava(env, raw, unsafe.Pointer(&b[0]), n)
	err := json.Unmarshal(b, &req)
	if err == nil {
		res, err = run(req)
	}
	if err != nil {
		res = map[string]string{"error": err.Error()}
	}
	data, _ := json.Marshal(res)
	return C.bytesToJava(env, unsafe.Pointer(&data[0]), C.int(len(data)))
}

func main() {}
