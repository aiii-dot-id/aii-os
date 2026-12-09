package bbb

import "context"

type replyFrameOverheadKey struct{}

func WithReplyFrameOverhead(ctx context.Context, bytes int) context.Context {
	return context.WithValue(ctx, replyFrameOverheadKey{}, bytes)
}

func ReplyFrameOverhead(ctx context.Context) int {
	n, _ := ctx.Value(replyFrameOverheadKey{}).(int)
	return n
}
