//go:generate mockgen -source=$GOFILE -destination=mock/mock_$GOFILE.gen.go -package=mock_$GOPACKAGE

package cognitosignin

import (
	"context"

	"github.com/aws/aws-sdk-go-v2/service/cognitoidentityprovider"
)

// Client は Cognito の管理者用認証の開始とチャレンジ応答を提供します。
type Client interface {
	AdminInitiateAuth(
		ctx context.Context,
		input *cognitoidentityprovider.AdminInitiateAuthInput,
		options ...func(*cognitoidentityprovider.Options),
	) (*cognitoidentityprovider.AdminInitiateAuthOutput, error)
	AdminRespondToAuthChallenge(
		ctx context.Context,
		input *cognitoidentityprovider.AdminRespondToAuthChallengeInput,
		options ...func(*cognitoidentityprovider.Options),
	) (*cognitoidentityprovider.AdminRespondToAuthChallengeOutput, error)
}

var _ Client = (*cognitoidentityprovider.Client)(nil)
