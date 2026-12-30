// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package agent

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hpke"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"

	"github.com/spf13/fileflow"
	"go.yaml.in/yaml/v3"

	"github.com/assanoff/one/config"
)

// PasswordEnv is where the master password is taken from: a variable, or a
// line of .env in the agent's folder.
const PasswordEnv = "ONE_AGENT_PASSWORD"

// TLSSecret is the key of the agent's certificate among the secrets, when
// they are encrypted; else it is KeyFile.
const TLSSecret = "tls"

// SecretRef begins a reference to a secret of secrets.yaml: secret:NAME. The
// name is the key that refers to it, bases.shop.data.password.
const SecretRef = "secret:"

// Mode is how the secrets are kept, and so how the agent starts.
type Mode string

// The modes; nothing but the files themselves says which one it is.
const (
	ModeOpen Mode = "open" // not encrypted
	ModeDisk Mode = "disk" // the master password is in .env: the agent starts by itself
	ModeAsk  Mode = "ask"  // the master password is nowhere: a person types it in
)

// ErrLocked is a secret nobody has given the master password for.
var ErrLocked = config.Refused("секреты зашифрованы, а мастер-пароль спросить некого: запустите в терминале, "+
	"задайте %s или оставьте пароль на диске: one agent passwd", PasswordEnv)

// errPassword is a master password that does not open the key.
var errPassword = errors.New("неверный мастер-пароль")

// Secrets is secrets.yaml of an agent's folder: the values secret:NAME stands
// for. The file is read at every use, so a secret changed is in effect at
// once. With a key in it the values are encrypted: to write one takes the
// public half of the key, to read one the private half, which is itself
// encrypted with the master password (Unlock).
type Secrets struct {
	dir string
	key hpke.PrivateKey // nil until Unlock, and when nothing is encrypted
}

// secretsFile is the file. A value is text, or base64 of the ciphertext.
type secretsFile struct {
	Key     *masterKey        `yaml:"key,omitempty"`
	Secrets map[string]string `yaml:"secrets"`
}

type masterKey struct {
	KDF     string `yaml:"kdf"`
	Rounds  int    `yaml:"rounds"`
	Salt    b64    `yaml:"salt"`
	Public  b64    `yaml:"public"`
	Private b64    `yaml:"private"` // AES-256-GCM, its nonce first
}

// b64 is bytes written as base64.
type b64 []byte

func (b b64) MarshalText() ([]byte, error) {
	return base64.StdEncoding.AppendEncode(nil, b), nil
}

func (b *b64) UnmarshalText(text []byte) (err error) {
	*b, err = base64.StdEncoding.AppendDecode(nil, text)
	return err
}

const kdfName = "pbkdf2-sha256"

// kdfRounds take about 0.1 s; the tests have fewer.
var kdfRounds = 600_000

// seal and open are the one suite of HPKE the secrets use. The name of a
// secret goes into the check: a value moved under another name does not open.
func seal(key hpke.PublicKey, name, value string) (string, error) {
	out, err := hpke.Seal(key, hpke.HKDFSHA256(), hpke.AES256GCM(), []byte(name), []byte(value))
	return base64.StdEncoding.EncodeToString(out), err
}

func open(key hpke.PrivateKey, name, sealed string) (string, error) {
	in, err := base64.StdEncoding.DecodeString(sealed)
	if err != nil {
		return "", err
	}
	out, err := hpke.Open(key, hpke.HKDFSHA256(), hpke.AES256GCM(), []byte(name), in)
	return string(out), err
}

func kem() hpke.KEM { return hpke.DHKEM(ecdh.X25519()) }

// wrapping is the cipher the private key is kept under.
func (k *masterKey) wrapping(password string) (cipher.AEAD, error) {
	key, err := pbkdf2.Key(sha256.New, password, k.Salt, k.Rounds, 32)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCMWithRandomNonce(block)
}

// wrap puts the key under the password.
func wrap(key hpke.PrivateKey, password string) (*masterKey, error) {
	private, err := key.Bytes()
	if err != nil {
		return nil, err
	}
	k := &masterKey{KDF: kdfName, Rounds: kdfRounds, Salt: make([]byte, 16), Public: key.PublicKey().Bytes()}
	_, _ = rand.Read(k.Salt) // never fails: crypto/rand panics instead
	aead, err := k.wrapping(password)
	if err != nil {
		return nil, err
	}
	k.Private = aead.Seal(nil, nil, private, nil)
	return k, nil
}

// unwrap opens the key; errPassword when the password is not the one.
func (k *masterKey) unwrap(password string) (hpke.PrivateKey, error) {
	aead, err := k.wrapping(password)
	if err != nil {
		return nil, err
	}
	private, err := aead.Open(nil, nil, k.Private, nil)
	if err != nil {
		return nil, errPassword
	}
	key, err := kem().NewPrivateKey(private)
	if err != nil {
		return nil, err
	}
	// Whoever put another public key here would read what is written next.
	if !bytes.Equal(key.PublicKey().Bytes(), k.Public) {
		return nil, fmt.Errorf("в %s подменен открытый ключ: one agent passwd --reset, и смените пароли, "+
			"которые записывали после подмены", SecretsFile)
	}
	return key, nil
}

// OpenSecrets are the secrets of the agent in dir; the file need not exist.
func OpenSecrets(dir string) *Secrets { return &Secrets{dir: dir} }

func (s *Secrets) path(name string) string {
	return filepath.Join(s.dir, filepath.FromSlash(name))
}

func (s *Secrets) load() (*secretsFile, error) {
	f := &secretsFile{Secrets: map[string]string{}}
	path := s.path(SecretsFile)
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return f, nil
	}
	if err != nil {
		return nil, err
	}
	broken := func(why string) error {
		return fmt.Errorf("%s испорчен: %s; верните его из копии или начните заново: one agent passwd --reset", path, why)
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(f); err != nil {
		if types, ok := errors.AsType[*yaml.TypeError](err); ok {
			return nil, broken(plainYAML(types.Errors[0]))
		}
		return nil, broken(err.Error())
	}
	if k := f.Key; k != nil && (k.KDF != kdfName || k.Rounds < 1) {
		return nil, broken("непонятный key")
	}
	if f.Secrets == nil {
		f.Secrets = map[string]string{}
	}
	return f, nil
}

// change writes what edit makes of the file.
func (s *Secrets) change(ctx context.Context, edit func(*secretsFile) error) error {
	const head = "# one agent: секреты. Менять только командами one agent config set и one agent passwd.\n"
	return rewrite(ctx, s.path(SecretsFile), head, func() (any, error) {
		f, err := s.load()
		if err != nil {
			return nil, err
		}
		return f, edit(f)
	})
}

// Mode tells how the secrets are kept.
func (s *Secrets) Mode() (Mode, error) {
	f, err := s.load()
	if err != nil {
		return "", err
	}
	if f.Key == nil {
		return ModeOpen, nil
	}
	env, err := config.ReadEnv(s.path(EnvFile))
	if err != nil {
		return "", err
	}
	if env[PasswordEnv] != "" {
		return ModeDisk, nil
	}
	return ModeAsk, nil
}

// Unlock opens the key with the master password: that of ONE_AGENT_PASSWORD,
// else of .env, else the one a person types when asked, with three tries; that
// of .env may be old, when passwd was stopped before it wrote the new one. ask
// puts a question whose answer is not shown; nil is nobody there: ErrLocked.
// The variable is cleared in any case: 1cv8 is not to have it.
func (s *Secrets) Unlock(ask func(question string, secret bool) (string, error)) error {
	password, question := os.Getenv(PasswordEnv), "мастер-пароль: "
	if err := os.Unsetenv(PasswordEnv); err != nil {
		return err
	}
	f, err := s.load()
	if err != nil || f.Key == nil {
		return err
	}
	if password != "" {
		if s.key, err = f.Key.unwrap(password); errors.Is(err, errPassword) {
			return fmt.Errorf("%w в переменной %s", err, PasswordEnv)
		}
		return err
	}
	env, err := config.ReadEnv(s.path(EnvFile))
	if err != nil {
		return err
	}
	if password = env[PasswordEnv]; password != "" {
		s.key, err = f.Key.unwrap(password)
		if !errors.Is(err, errPassword) {
			return err
		}
		if ask == nil {
			return fmt.Errorf("%w в %s", err, s.path(EnvFile))
		}
		question = "мастер-пароль в " + s.path(EnvFile) + " не подходит, введите верный: "
	}
	if ask == nil {
		return ErrLocked
	}
	for range 3 {
		if password, err = ask(question, true); err != nil {
			return err
		}
		if s.key, err = f.Key.unwrap(password); !errors.Is(err, errPassword) {
			return err
		}
		question = "не подходит, еще раз: "
	}
	return config.Refused("%w; если он забыт: one agent passwd --reset", errPassword)
}

// Has tells of a secret whether it is written; that takes no password.
func (s *Secrets) Has(name string) (bool, error) {
	f, err := s.load()
	if err != nil {
		return false, err
	}
	_, ok := f.Secrets[name]
	return ok, nil
}

// Get is the value of a secret.
func (s *Secrets) Get(name string) (string, error) {
	f, err := s.load()
	if err != nil {
		return "", err
	}
	return s.value(f, name)
}

func (s *Secrets) value(f *secretsFile, name string) (string, error) {
	v, ok := f.Secrets[name]
	switch {
	case !ok:
		return "", config.NotFound("секрет %s не задан: one agent config set", name)
	case f.Key == nil:
		return v, nil
	case s.key == nil:
		return "", ErrLocked
	}
	v, err := open(s.key, name, v)
	if err != nil {
		return "", fmt.Errorf("секрет %s не расшифрован: он испорчен или записан для другого ключа, запишите его заново", name)
	}
	return v, nil
}

// Set writes secrets by their names; the master password is not needed for
// that.
func (s *Secrets) Set(ctx context.Context, values map[string]string) error {
	return s.change(ctx, func(f *secretsFile) error {
		if f.Key == nil {
			maps.Copy(f.Secrets, values)
			return nil
		}
		key, err := kem().NewPublicKey(f.Key.Public)
		if err != nil {
			return fmt.Errorf("%s испорчен: %w", SecretsFile, err)
		}
		for name, v := range values {
			if f.Secrets[name], err = seal(key, name, v); err != nil {
				return err
			}
		}
		return nil
	})
}

// Remove forgets secrets; those that are not there are no error.
func (s *Secrets) Remove(ctx context.Context, names ...string) error {
	return s.change(ctx, func(f *secretsFile) error {
		for _, name := range names {
			delete(f.Secrets, name)
		}
		return nil
	})
}

// SetPassword changes the master password of secrets that are open to it; ""
// takes the encryption off. keep leaves the password in .env. An agent that
// runs reads on, for the key stays the same, but for the encryption put on:
// it does not have the key.
func (s *Secrets) SetPassword(ctx context.Context, password string, keep bool) error {
	err := s.change(ctx, func(f *secretsFile) (err error) {
		if f.Key != nil && s.key == nil { // with no secrets there too
			return ErrLocked
		}
		for name := range f.Secrets {
			if f.Secrets[name], err = s.value(f, name); err != nil {
				return err
			}
		}
		if f.Key = nil; password == "" {
			return nil
		}
		switch key, err := os.ReadFile(s.path(KeyFile)); {
		case err == nil:
			f.Secrets[TLSSecret] = string(key)
		case !errors.Is(err, fs.ErrNotExist): // it is a secret already
			return err
		}
		if s.key == nil {
			if s.key, err = kem().GenerateKey(); err != nil {
				return err
			}
		}
		if f.Key, err = wrap(s.key, password); err != nil {
			return err
		}
		for name, v := range f.Secrets {
			if f.Secrets[name], err = seal(s.key.PublicKey(), name, v); err != nil {
				return err
			}
		}
		return nil
	})
	if err == nil && password != "" {
		err = remove(s.path(KeyFile))
	}
	if err != nil {
		return err
	}
	return s.keepPassword(password, keep)
}

// Renew makes the certificate of the agent for hosts and leaves no secrets:
// for a new agent, and for one whose password is forgotten. The master
// password is as SetPassword has it. It returns the fingerprint of the
// certificate.
func (s *Secrets) Renew(ctx context.Context, password string, keep bool, hosts []string) (string, error) {
	cert, key, err := MakeCert(hosts)
	if err != nil {
		return "", err
	}
	s.key = nil
	if err = remove(s.path(SecretsFile)); err == nil {
		err = os.MkdirAll(filepath.Dir(s.path(CertFile)), 0o700)
	}
	if err == nil {
		err = fileflow.ReplaceBytes(s.path(KeyFile), key, 0o600)
	}
	if err == nil {
		err = fileflow.ReplaceBytes(s.path(CertFile), cert, 0o644)
	}
	if err == nil {
		err = s.SetPassword(ctx, password, keep)
	}
	if err != nil {
		return "", err
	}
	return CertFingerprint(s.path(CertFile))
}

// keepPassword leaves the password in .env, or takes it away from there.
func (s *Secrets) keepPassword(password string, keep bool) error {
	if password == "" || !keep {
		return remove(s.path(EnvFile))
	}
	// The quotes keep the spaces at the ends; one pair of them is taken off.
	return fileflow.ReplaceBytes(s.path(EnvFile), []byte(PasswordEnv+`="`+password+"\"\n"), 0o600)
}

func remove(path string) error {
	if err := os.Remove(path); !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}
