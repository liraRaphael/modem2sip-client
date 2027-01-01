/*
File: register.go
Description: Keeps the SIP account registered on the Asterisk server, renewing it before it expires.
Authors: liraRaphael and Claude (AI)
*/

package sip

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"github.com/emiago/sipgo"
	sipmsg "github.com/emiago/sipgo/sip"
	"go.uber.org/zap"
)

// registration keeps the account registered, so Asterisk can call us.
type registration struct {
	client  *sipgo.Client
	auth    sipgo.DigestAuth
	server  sipmsg.Uri
	account sipmsg.Uri
	contact sipmsg.ContactHeader
	callID  sipmsg.CallIDHeader
	cseq    uint32

	timeout, retry time.Duration
}

// register asks for the given duration and returns the one granted. Zero
// removes the registration.
func (r *registration) register(ctx context.Context, expiry time.Duration) (time.Duration, error) {
	ctx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()

	req := sipmsg.NewRequest(sipmsg.REGISTER, r.server)
	from := &sipmsg.FromHeader{Address: r.account, Params: sipmsg.NewParams()}
	from.Params.Add("tag", sipmsg.GenerateTagN(16))
	callID := r.callID
	r.cseq++
	seconds := int(expiry / time.Second)
	expires := sipmsg.ExpiresHeader(seconds)
	req.AppendHeader(from)
	req.AppendHeader(&sipmsg.ToHeader{Address: r.account, Params: sipmsg.NewParams()})
	req.AppendHeader(&callID)
	req.AppendHeader(&sipmsg.CSeqHeader{SeqNo: r.cseq, MethodName: sipmsg.REGISTER})
	req.AppendHeader(sipmsg.HeaderClone(&r.contact))
	req.AppendHeader(&expires)

	res, err := r.client.Do(ctx, req)
	if err != nil {
		return 0, fmt.Errorf("sip: register: %w", err)
	}
	if res.StatusCode == sipmsg.StatusUnauthorized || res.StatusCode == sipmsg.StatusProxyAuthRequired {
		if res, err = r.client.DoDigestAuth(ctx, req, res, r.auth); err != nil {
			return 0, fmt.Errorf("sip: register: %w", err)
		}
		r.cseq = req.CSeq().SeqNo
	}
	if !res.IsSuccess() {
		return 0, fmt.Errorf("sip: register: server answered %d %s", res.StatusCode, res.Reason)
	}
	return grantedExpiry(res, r.contact.Address.User, expiry), nil
}

// grantedExpiry reads how long the server keeps the registration, which may be
// shorter than what was asked.
func grantedExpiry(res *sipmsg.Response, user string, asked time.Duration) time.Duration {
	for _, h := range res.GetHeaders("Contact") {
		contact, ok := h.(*sipmsg.ContactHeader)
		if !ok || contact.Address.User != user {
			continue
		}
		if value, ok := contact.Params.Get("expires"); ok {
			if n, err := strconv.Atoi(value); err == nil && n > 0 {
				return time.Duration(n) * time.Second
			}
		}
	}
	if h := res.GetHeader("Expires"); h != nil {
		if n, err := strconv.Atoi(h.Value()); err == nil && n > 0 {
			return time.Duration(n) * time.Second
		}
	}
	return asked
}

// keep renews the registration until ctx ends, retrying after failures.
func (r *registration) keep(ctx context.Context, expiry, granted time.Duration, log *zap.Logger) {
	wait := granted * 4 / 5
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(max(wait, time.Second)):
		}

		granted, err := r.register(ctx, expiry)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			log.Warn("SIP registration failed; retry scheduled",
				zap.Error(err),
				zap.Duration("retry_in", r.retry),
				zap.String("entity", "sip_registration"))
			wait = r.retry
			continue
		}
		wait = granted * 4 / 5
		log.Info("SIP registration renewed",
			zap.Duration("granted", granted),
			zap.Duration("renew_in", wait),
			zap.String("entity", "sip_registration"))
	}
}
