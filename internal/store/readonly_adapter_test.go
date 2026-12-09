package store

import "context"

func inspectCopyForTest(ctx context.Context, path, scratch string) (MirrorHead, RuntimeFacts, error) {
	return InspectCopy(ctx, path, scratch)
}

func checkImageForTest(ctx context.Context, path, scratch string) error {
	return checkDatabaseImage(ctx, path, scratch)
}
