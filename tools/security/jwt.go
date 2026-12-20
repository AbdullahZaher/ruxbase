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

// unverifiedClaimsValidator applies the same exp, nbf and iat checks as
// ParseUnverifiedJWT, so the rejections match the original FindAuthRecordByToken.
var unverifiedClaimsValidator = jwt.NewValidator(jwt.WithIssuedAt())

// keyFuncJWTParser has no method restriction: ParseJWTWithKeyFunc checks the
// signing method itself, after keyFunc, in the original order.
var keyFuncJWTParser = jwt.NewParser()

// ParseJWTWithKeyFunc parses a JWT once, in the order of the original
// FindAuthRecordByToken: the claims are checked first (exp, nbf, iat), then
// keyFunc resolves the verification key from them (the record lookup), then the
// signing method must be HS256, and finally the signature and the exp and nbf
// claims are verified. Errors from the claims, keyFunc and the signing method
// are returned unwrapped.
func ParseJWTWithKeyFunc(token string, keyFunc func(claims jwt.MapClaims) (string, error)) (jwt.MapClaims, error) {
	var callbackErr error
	parsedToken, err := keyFuncJWTParser.Parse(token, func(t *jwt.Token) (any, error) {
		claims, ok := t.Claims.(jwt.MapClaims)
		if !ok {
			callbackErr = errors.New("invalid token claims")
			return nil, callbackErr
		}
		if callbackErr = unverifiedClaimsValidator.Validate(claims); callbackErr != nil {
			return nil, callbackErr
		}
		key, err := keyFunc(claims)
		if err != nil {
			callbackErr = err
			return nil, callbackErr
		}
		if t.Method.Alg() != jwt.SigningMethodHS256.Alg() {
			callbackErr = disallowedMethodError(token)
			return nil, callbackErr
		}
		return []byte(key), nil
	})
	if callbackErr != nil {
		return nil, callbackErr
	}
	if err != nil {
		return nil, err
	}

	if claims, ok := parsedToken.Claims.(jwt.MapClaims); ok && parsedToken.Valid {
		return claims, nil
	}

	return nil, errors.New("unable to parse token")
}

// disallowedMethodError returns the error ParseJWT reports for a token whose
// signing method is not HS256.
func disallowedMethodError(token string) error {
	if _, err := ParseJWT(token, ""); err != nil {
		return err
	}
	return errors.New("unable to parse token")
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
