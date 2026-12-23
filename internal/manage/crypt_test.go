package manage

import "testing"

func TestSHA512Crypt(t *testing.T) {
	// The first as `openssl passwd -6` makes it, the others the
	// specification's own.
	for _, c := range []struct{ setting, key, want string }{
		{"$6$saltstring", "Hello world!",
			"$6$saltstring$svn8UoSVapNtMuq1ukKS4tPQd8iKwSMHWjl/O817G3uBnIFNjnQJuesI68u4OTLiBFdcbYEdFCoEOfaS35inz1"},
		{"$6$rounds=10000$saltstringsaltstring", "Hello world!",
			"$6$rounds=10000$saltstringsaltst$OW1/O6BYHV6BcXZu8QVeXbDWra3Oeqh0sbHbbMCVNSnCM/UrjmM0Dp8vOuZeHBy/YTBmSK6H9qs/y3RnOaw5v."},
		{"$6$rounds=5000$toolongsaltstring", "This is just a test",
			"$6$rounds=5000$toolongsaltstrin$lQ8jolhgVRVhY4b5pZKaysCLi0QBxGoNeKQzQ3glMhwllF7oGDZxUhx1yxdYcz/e1JSbq3y6JMxxl8audkUEm0"},
	} {
		if got, err := sha512crypt(c.key, c.setting); err != nil || got != c.want {
			t.Errorf("%s:\n got %s, %v\nwant %s", c.setting, got, err, c.want)
		}
	}
	h, err := hashPassword("Şifre-çok gizli 12")
	if err != nil || !checkPassword("Şifre-çok gizli 12", h) || checkPassword("Sifre-cok gizli 12", h) {
		t.Errorf("hash %q, %v", h, err)
	}
	if checkPassword("", "") || checkPassword("x", "!") {
		t.Error("no hash takes any password")
	}
}
