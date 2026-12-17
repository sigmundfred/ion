package firetv

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"math/big"
	"os"
	"path/filepath"
)

// LoadOrCreateKey reads the RSA key at path (PEM, PKCS#1 or PKCS#8, like
// ~/.android/adbkey) or creates a new 2048-bit key there. Keep this file: the
// TVs remember the key once "Always allow from this computer" was ticked.
func LoadOrCreateKey(path string) (*rsa.PrivateKey, bool, error) {
	if b, err := os.ReadFile(path); err == nil {
		blk, _ := pem.Decode(b)
		if blk == nil {
			return nil, false, errors.New(path + ": not a PEM key")
		}
		if k, err := x509.ParsePKCS1PrivateKey(blk.Bytes); err == nil {
			return k, false, nil
		}
		k, err := x509.ParsePKCS8PrivateKey(blk.Bytes)
		if err != nil {
			return nil, false, err
		}
		rk, ok := k.(*rsa.PrivateKey)
		if !ok {
			return nil, false, errors.New(path + ": not an RSA key")
		}
		return rk, false, nil
	} else if !os.IsNotExist(err) {
		return nil, false, err
	}
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, false, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, false, err
	}
	der, _ := x509.MarshalPKCS8PrivateKey(k)
	if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), 0o600); err != nil {
		return nil, false, err
	}
	return k, true, nil
}

// AndroidPublicKey encodes pub in the format adbd expects in AUTH(RSAPUBLICKEY):
// base64 of the mincrypt RSAPublicKey struct, a space, a comment and a NUL.
func AndroidPublicKey(pub *rsa.PublicKey, comment string) ([]byte, error) {
	const words = 64 // 2048 bits
	if pub.N.BitLen() != 2048 {
		return nil, errors.New("adb keys must be 2048-bit RSA")
	}
	buf := make([]byte, 4+4+words*4+words*4+4)
	binary.LittleEndian.PutUint32(buf[0:], words)
	// n0inv = -1 / n[0] mod 2^32
	r32 := new(big.Int).Lsh(big.NewInt(1), 32)
	n0 := new(big.Int).Mod(pub.N, r32)
	inv := new(big.Int).ModInverse(n0, r32)
	n0inv := new(big.Int).Sub(r32, inv)
	binary.LittleEndian.PutUint32(buf[4:], uint32(n0inv.Uint64()))
	putLE(buf[8:8+words*4], pub.N)
	// rr = (2^2048)^2 mod n
	rr := new(big.Int).Exp(big.NewInt(2), big.NewInt(4096), pub.N)
	putLE(buf[8+words*4:8+2*words*4], rr)
	binary.LittleEndian.PutUint32(buf[8+2*words*4:], uint32(pub.E))
	out := base64.StdEncoding.EncodeToString(buf) + " " + comment + "\x00"
	return []byte(out), nil
}

func putLE(dst []byte, x *big.Int) {
	be := x.FillBytes(make([]byte, len(dst)))
	for i := range be {
		dst[i] = be[len(be)-1-i]
	}
}

// Fingerprint returns a short id of the key, for logs.
func Fingerprint(pub *rsa.PublicKey) string {
	h := sha256.Sum256(pub.N.Bytes())
	return hex.EncodeToString(h[:6])
}
