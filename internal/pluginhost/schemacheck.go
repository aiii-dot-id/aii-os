package pluginhost

import (
	"errors"

	"github.com/aiii-dot-id/aii-os/internal/packagefmt"
)

func heldDeclarations(pkgPath string, res *packagefmt.Result) map[string][]byte {
	m := res.Manifest
	declared := []string{SettingsFile, WebhooksFile, ScheduleFile, SubscriptionsFile, EmbeddingsFile, ModelsFile, packagefmt.ValidationFile}
	for _, decl := range append(append([]packagefmt.InterfaceDecl{}, m.Interfaces.Core...), m.Interfaces.Optional...) {
		declared = append(declared, descriptorFile(decl))
	}
	return walkMembers(pkgPath, res, nil, declared...)
}

func CheckPackageSchemas(pkgPath string, res *packagefmt.Result, schemaBound int) error {
	if res == nil || res.Manifest == nil || res.Manifest.Interfaces == nil {
		return errors.New("pluginhost: no verified manifest to check the schemas of")
	}
	_, err := loadDescriptors(pkgPath, res, heldDeclarations(pkgPath, res), res.Manifest, schemaBound)
	return err
}
