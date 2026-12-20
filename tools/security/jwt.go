package security

import (
	"errors"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// ParseUnverifiedJWT parses JWT and returns its claims
// but DOES NOT verify the signature.
//
// It verifies only the exp, iat and nbf claims.
func ParseUnverifiedJWT(token string) (jwt.MapClaims, error) {
	claims := jwt.MapClaims{}

	parser := &jwt.Parser{}
	_, _, err := parser.ParseUnverified(token, claims)

	if err == nil {
		err = jwt.NewValidator(jwt.WithIssuedAt()).Validate(claims)
	}

	return claims, err
}

// ParseJWT verifies and parses JWT and returns its claims.
func ParseJWT(token string, verificationKey string) (jwt.MapClaims, error) {
	parser := jwt.NewParser(jwt.WithValidMethods([]string{"HS256"}))

	parsedToken, err := parser.Parse(token, func(t *jwt.Token) (any, error) {
		return []byte(verificationKey), nil
	})
	if err != nil {
		return nil, err
	}

	if claims, ok := parsedToken.Claims.(jwt.MapClaims); ok && parsedToken.Valid {
		return claims, nil
	}

	return nil, errors.New("unable to parse token")
}

// hs256JWTParser verifies HS256 tokens. The library checks exp and nbf again
// after the signature, as ParseJWT does.
var hs256JWTParser = jwt.NewParser(jwt.WithValidMethods([]string{"HS256"}))

// unverifiedClaimsValidator applies the same exp, nbf and iat checks as
// ParseUnverifiedJWT, so the rejections match the original FindAuthRecordByToken.
var unverifiedClaimsValidator = jwt.NewValidator(jwt.WithIssuedAt())

// ParseJWTWithKeyFunc parses an HS256 JWT once. The claims are checked first,
// then keyFunc resolves the verification key from them, and finally the
// signature is verified. A token rejected on its claims never reaches keyFunc.
func ParseJWTWithKeyFunc(token string, keyFunc func(claims jwt.MapClaims) (string, error)) (jwt.MapClaims, error) {
	var claimsErr error
	parsedToken, err := hs256JWTParser.Parse(token, func(t *jwt.Token) (any, error) {
		claims, ok := t.Claims.(jwt.MapClaims)
		if !ok {
			return nil, errors.New("invalid token claims")
		}
		if claimsErr = unverifiedClaimsValidator.Validate(claims); claimsErr != nil {
			return nil, claimsErr
		}
		key, err := keyFunc(claims)
		if err != nil {
			return nil, err
		}
		return []byte(key), nil
	})
	if claimsErr != nil {
		return nil, claimsErr
	}
	if err != nil {
		return nil, err
	}

	if claims, ok := parsedToken.Claims.(jwt.MapClaims); ok && parsedToken.Valid {
		return claims, nil
	}

	return nil, errors.New("unable to parse token")
}

// NewJWT generates and returns new HS256 signed JWT.
func NewJWT(payload jwt.MapClaims, signingKey string, duration time.Duration) (string, error) {
	claims := jwt.MapClaims{
		// @todo consider with the refactoring to either remove the
		// duration argument or make it always take precedence?
		"exp": time.Now().Add(duration).Unix(),
	}

	for k, v := range payload {
		claims[k] = v
	}

	return jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte(signingKey))
}
