package manage

import (
	"crypto/rand"
	"crypto/sha512"
	"crypto/subtle"
	"errors"
	"strconv"
	"strings"
)

// The password is kept as crypt(3)'s SHA-512 hash: the one form that both the
// panel and the SSH server (through /etc/shadow) can check it against. The Go
// library has no crypt, so here it is, after Ulrich Drepper's specification.

const (
	cryptAlphabet = "./0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"
	cryptRounds   = 50000
)

// hashPassword hashes password with a new salt.
func hashPassword(password string) (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	for i := range b {
		b[i] = cryptAlphabet[b[i]&63]
	}
	return sha512crypt(password, "$6$rounds="+strconv.Itoa(cryptRounds)+"$"+string(b[:]))
}

// checkPassword reports whether password is the one hash was made from.
func checkPassword(password, hash string) bool {
	got, err := sha512crypt(password, hash)
	return err == nil && subtle.ConstantTimeCompare([]byte(got), []byte(hash)) == 1
}

// sha512crypt is crypt(password, setting); setting may be a whole hash.
func sha512crypt(password, setting string) (string, error) {
	rest, ok := strings.CutPrefix(setting, "$6$")
	if !ok {
		return "", errors.New("manage: not a SHA-512 hash")
	}
	rounds, prefix := 5000, "$6$"
	if r, ok := strings.CutPrefix(rest, "rounds="); ok {
		n, after, ok := strings.Cut(r, "$")
		v, err := strconv.Atoi(n)
		if !ok || err != nil || v < 1000 || v > 1000000 {
			return "", errors.New("manage: bad number of rounds")
		}
		rounds, rest, prefix = v, after, "$6$rounds="+n+"$"
	}
	salt, _, _ := strings.Cut(rest, "$")
	if len(salt) > 16 {
		salt = salt[:16]
	}
	p, s := []byte(password), []byte(salt)

	b := sha512.New()
	b.Write(p)
	b.Write(s)
	b.Write(p)
	bs := b.Sum(nil)

	a := sha512.New()
	a.Write(p)
	a.Write(s)
	a.Write(repeat(bs, len(p)))
	for n := len(p); n > 0; n >>= 1 {
		if n&1 != 0 {
			a.Write(bs)
		} else {
			a.Write(p)
		}
	}
	as := a.Sum(nil)

	d := sha512.New()
	for range p {
		d.Write(p)
	}
	ps := repeat(d.Sum(nil), len(p))
	d.Reset()
	for i := 0; i < 16+int(as[0]); i++ {
		d.Write(s)
	}
	ss := repeat(d.Sum(nil), len(s))

	c := sha512.New()
	for i := 0; i < rounds; i++ {
		c.Reset()
		if i&1 != 0 {
			c.Write(ps)
		} else {
			c.Write(as)
		}
		if i%3 != 0 {
			c.Write(ss)
		}
		if i%7 != 0 {
			c.Write(ps)
		}
		if i&1 != 0 {
			c.Write(as)
		} else {
			c.Write(ps)
		}
		as = c.Sum(as[:0])
	}

	out := []byte(prefix + salt + "$")
	put := func(v uint32, n int) {
		for ; n > 0; n-- {
			out = append(out, cryptAlphabet[v&63])
			v >>= 6
		}
	}
	for i, x := 0, [3]int{0, 21, 42}; i < 21; i++ {
		put(uint32(as[x[0]])<<16|uint32(as[x[1]])<<8|uint32(as[x[2]]), 4)
		x = [3]int{(x[1] + 1) % 63, (x[2] + 1) % 63, (x[0] + 1) % 63}
	}
	put(uint32(as[63]), 2)
	return string(out), nil
}

// repeat is b over and over, n bytes of it.
func repeat(b []byte, n int) []byte {
	out := make([]byte, 0, n+len(b))
	for len(out) < n {
		out = append(out, b...)
	}
	return out[:n]
}
