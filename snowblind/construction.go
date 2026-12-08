package snowblind

// These functions follow Fig. 4, f(c,y)=cy, of the Snowblind paper, using
// additive group notation. The API in snowblind.go checks encodings and protects
// one-use session state. The helpers in group.go only spell out group arithmetic.

// signerSecrets combines the long-lived signing key x with the fresh commitment
// randomness a, b and y for one exchange.
type signerSecrets struct {
	x, a, b, y *scalar
}

// clientSecrets retains the original message, commitment and private blinding
// values between Blind and Unblind. Only the blinded challenge goes to the
// signer.
type clientSecrets struct {
	X, A, B, R                 *point
	r, alpha, alphaOverBeta, c *scalar
	message                    []byte
}

// makeCommitment computes the pair of public points sent before the signer
// learns the client's challenge.
// DISSYF SNIPPET SnowblindCommit BEGIN
func makeCommitment(a, b, y *scalar) (A, B *point) {
	A = base(a)                        // A = aG.
	B = pointSum(base(b), scale(y, h)) // B = bG + yH.
	return A, B
}

// DISSYF SNIPPET SnowblindCommit END

// blindMessage combines the client's private randomness with the commitment and
// message hash to form the blinded scalar c.
// DISSYF SNIPPET SnowblindBlind BEGIN
func blindMessage(X, A, B *point, message []byte, alpha, beta, r *scalar) clientSecrets {
	alphaOverBeta := mul(alpha, inverse(beta))
	R := pointSum(base(r), scale(alphaOverBeta, A), scale(alpha, B))
	e := hashChallenge(X, message, R)
	c := mul(beta, e)
	return clientSecrets{
		X: X, A: A, B: B, R: R, message: message,
		r: r, alpha: alpha, alphaOverBeta: alphaOverBeta, c: c,
	}
}

// DISSYF SNIPPET SnowblindBlind END

// answerChallenge uses the signer's commitment randomness to answer the one
// blinded challenge authorized for this session.
// DISSYF SNIPPET SnowblindRespond BEGIN
func answerChallenge(s signerSecrets, c *scalar) Response {
	z := sum(s.a, mul(mul(c, s.y), s.x)) // z = a + cyx.
	return Response{Z: z.Encode(), B: s.b.Encode(), Y: s.y.Encode()}
}

// DISSYF SNIPPET SnowblindRespond END

// unblind checks the signer's opening and response against the original
// commitment, then removes the client's blinding to produce a verifiable
// signature.
// DISSYF SNIPPET SnowblindUnblind BEGIN
func (s clientSecrets) unblind(z, b, y *scalar) (Signature, error) {
	B := pointSum(base(b), scale(y, h))
	if y.IsZero() || !B.Equal(s.B) {
		return Signature{}, ErrResponse // Check the opening B = bG + yH.
	}
	if !base(z).Equal(pointSum(s.A, scale(mul(s.c, y), s.X))) {
		return Signature{}, ErrResponse // Check zG = A + cyX.
	}
	Z := sum(s.r, mul(s.alphaOverBeta, z), mul(s.alpha, b))
	Y := mul(s.alpha, y)
	if !verifySignature(s.X, s.message, s.R, Z, Y) {
		return Signature{}, ErrResponse
	}
	return Signature{R: s.R.Encode(), Z: Z.Encode(), Y: Y.Encode()}, nil
}

// DISSYF SNIPPET SnowblindUnblind END

// verifySignature checks the Snowblind group equation for the public key and
// exact message bytes.
// DISSYF SNIPPET SnowblindVerify BEGIN
func verifySignature(X *point, message []byte, R *point, Z, Y *scalar) bool {
	if Y.IsZero() {
		return false
	}
	e := hashChallenge(X, message, R)
	left := pointSum(base(Z), scale(Y, h))
	right := pointSum(R, scale(mul(e, Y), X))
	return left.Equal(right) // ZG + YH = R + eYX.
}

// DISSYF SNIPPET SnowblindVerify END
