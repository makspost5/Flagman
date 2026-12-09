package auth

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rsa"
	_ "crypto/sha256" // SHA-256 for RS256, PS256, ES256
	_ "crypto/sha512" // SHA-384 and SHA-512
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"strings"
)

// The ID token is a JWS in compact form: header.payload.signature, each base64url without
// padding. The hub checks the signature with the provider's published keys (JWKS) and
// accepts only the asymmetric algorithms below; "none" and HMAC are refused, so a token can
// never be signed with a key the hub holds or with no key.

type algorithm struct {
	hash  crypto.Hash
	kty   string // RSA or EC
	pss   bool
	curve elliptic.Curve
}

var algorithms = map[string]algorithm{
	"RS256": {hash: crypto.SHA256, kty: "RSA"},
	"RS384": {hash: crypto.SHA384, kty: "RSA"},
	"RS512": {hash: crypto.SHA512, kty: "RSA"},
	"PS256": {hash: crypto.SHA256, kty: "RSA", pss: true},
	"PS384": {hash: crypto.SHA384, kty: "RSA", pss: true},
	"PS512": {hash: crypto.SHA512, kty: "RSA", pss: true},
	"ES256": {hash: crypto.SHA256, kty: "EC", curve: elliptic.P256()},
	"ES384": {hash: crypto.SHA384, kty: "EC", curve: elliptic.P384()},
	"ES512": {hash: crypto.SHA512, kty: "EC", curve: elliptic.P521()},
}

// jwk is one key of a JSON Web Key Set.
type jwk struct {
	Kty string `json:"kty"`
	Kid string `json:"kid"`
	Use string `json:"use"`
	Alg string `json:"alg"`
	N   string `json:"n"`
	E   string `json:"e"`
	Crv string `json:"crv"`
	X   string `json:"x"`
	Y   string `json:"y"`
}

type jwtHeader struct {
	Alg  string   `json:"alg"`
	Kid  string   `json:"kid"`
	Typ  string   `json:"typ"`
	Crit []string `json:"crit"`
}

var errNoKey = errors.New("no key of the identity provider matches the token")

// parseJWT splits a compact JWS and decodes its header and payload. It does not verify.
func parseJWT(token string) (jwtHeader, []byte, []byte, string, error) {
	var h jwtHeader
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return h, nil, nil, "", errors.New("the ID token is not a signed JWT")
	}
	hb, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil || json.Unmarshal(hb, &h) != nil {
		return h, nil, nil, "", errors.New("the ID token header is not valid")
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return h, nil, nil, "", errors.New("the ID token payload is not valid")
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return h, nil, nil, "", errors.New("the ID token signature is not valid")
	}
	return h, payload, sig, parts[0] + "." + parts[1], nil
}

// verifySignature checks sig over signed with any of keys that fits the header.
func verifySignature(h jwtHeader, signed string, sig []byte, keys []jwk) error {
	alg, ok := algorithms[h.Alg]
	if !ok {
		return fmt.Errorf("the ID token is signed with %q, which the hub does not accept", h.Alg)
	}
	if len(h.Crit) > 0 {
		return errors.New("the ID token has critical header extensions the hub does not know")
	}
	hasher := alg.hash.New()
	hasher.Write([]byte(signed))
	digest := hasher.Sum(nil)

	tried := false
	for _, k := range keys {
		if k.Kty != alg.kty || (k.Use != "" && k.Use != "sig") || (k.Alg != "" && k.Alg != h.Alg) {
			continue
		}
		if h.Kid != "" && k.Kid != h.Kid {
			continue
		}
		pub, err := publicKey(k, alg)
		if err != nil {
			continue
		}
		tried = true
		if verifyWith(pub, alg, digest, sig) {
			return nil
		}
	}
	if !tried {
		return errNoKey
	}
	return errors.New("the ID token signature does not match the identity provider's key")
}

func verifyWith(pub crypto.PublicKey, alg algorithm, digest, sig []byte) bool {
	switch key := pub.(type) {
	case *rsa.PublicKey:
		if alg.pss {
			opts := &rsa.PSSOptions{SaltLength: rsa.PSSSaltLengthEqualsHash, Hash: alg.hash}
			return rsa.VerifyPSS(key, alg.hash, digest, sig, opts) == nil
		}
		return rsa.VerifyPKCS1v15(key, alg.hash, digest, sig) == nil
	case *ecdsa.PublicKey:
		size := (key.Curve.Params().BitSize + 7) / 8
		if len(sig) != 2*size {
			return false
		}
		r := new(big.Int).SetBytes(sig[:size])
		s := new(big.Int).SetBytes(sig[size:])
		return ecdsa.Verify(key, digest, r, s)
	}
	return false
}

// publicKey turns a JWK into a key for alg. RSA keys shorter than 2048 bits are refused.
func publicKey(k jwk, alg algorithm) (crypto.PublicKey, error) {
	switch k.Kty {
	case "RSA":
		n, err1 := base64.RawURLEncoding.DecodeString(k.N)
		e, err2 := base64.RawURLEncoding.DecodeString(k.E)
		if err1 != nil || err2 != nil || len(e) == 0 || len(e) > 4 {
			return nil, errors.New("bad RSA key")
		}
		key := &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: int(new(big.Int).SetBytes(e).Int64())}
		if key.N.BitLen() < 2048 || key.E < 3 || key.E%2 == 0 {
			return nil, errors.New("weak RSA key")
		}
		return key, nil
	case "EC":
		if alg.curve == nil || k.Crv != alg.curve.Params().Name {
			return nil, errors.New("EC key on another curve")
		}
		x, err1 := base64.RawURLEncoding.DecodeString(k.X)
		y, err2 := base64.RawURLEncoding.DecodeString(k.Y)
		size := (alg.curve.Params().BitSize + 7) / 8
		if err1 != nil || err2 != nil || len(x) != size || len(y) != size {
			return nil, errors.New("bad EC key")
		}
		// Parse through the uncompressed point encoding, which checks that the point is
		// on the curve.
		point := append([]byte{4}, append(x, y...)...)
		key, err := ecdsa.ParseUncompressedPublicKey(alg.curve, point)
		if err != nil {
			return nil, err
		}
		return key, nil
	}
	return nil, errors.New("unknown key type")
}
