package main

import (
	"context"
	"fmt"
	"net/http"
	"time"

	librespot "github.com/devgianlu/go-librespot"
	devicespb "github.com/devgianlu/go-librespot/proto/spotify/connectstate/devices"
	"github.com/devgianlu/go-librespot/session"
)

func openSession(ctx context.Context, options cliOptions) (*session.Session, *http.Client, error) {
	stored, exists, err := loadCredentials(options.credentialPath)
	options.debug.Printf("session_start stored_credentials=%t", exists)
	if err != nil {
		return nil, nil, err
	}
	var auth any
	var cancelLoginWait context.CancelFunc
	var loginWaitDone chan struct{}
	if exists {
		auth = session.StoredCredentials{Username: stored.Username, Data: stored.Data}
	} else {
		auth = session.DeviceAuthCredentials{OnCode: func(code *session.DeviceAuthCode) {
			if code == nil {
				return
			}
			ui.Panel("Spotify Sign-In", []string{
				fmt.Sprintf("Open: %s", code.VerificationUrl),
				fmt.Sprintf("Code: %s", code.UserCode),
			})
			if cancelLoginWait != nil {
				cancelLoginWait()
				<-loginWaitDone
			}
			waitCtx, stop := context.WithCancel(ctx)
			cancelLoginWait = stop
			loginWaitDone = make(chan struct{})
			go func() {
				defer close(loginWaitDone)
				_ = waitWithProgress(waitCtx, "Waiting for browser approval", time.Until(code.ExpiresAt))
			}()
		}}
	}
	client := librespot.NewHttpClient()
	if options.debug != nil {
		client.Transport = &debugTransport{base: client.Transport, logger: options.debug}
	}
	sess, err := session.NewSessionFromOptions(ctx, &session.Options{
		Log:         &librespot.NullLogger{},
		DeviceType:  devicespb.DeviceType_COMPUTER,
		DeviceId:    stored.DeviceID,
		Credentials: auth,
		Client:      client,
	})
	if cancelLoginWait != nil {
		cancelLoginWait()
		<-loginWaitDone
	}
	if err != nil {
		return nil, nil, fmt.Errorf("Spotify login: %w", err)
	}
	if !exists {
		stored.Username = sess.Username()
		stored.Data = sess.StoredCredentials()
		if err := stored.save(options.credentialPath); err != nil {
			sess.Close()
			return nil, nil, fmt.Errorf("saving credentials: %w", err)
		}
	}
	ui.Success("Signed in as %s", sess.Username())
	options.debug.Printf("session_authenticated")
	return sess, client, nil
}
