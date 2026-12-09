package pluginhost

import (
	"os"

	"github.com/aiii-dot-id/aii-os/internal/packagefmt"
	"github.com/aiii-dot-id/aii-os/internal/pluginfacility"
)

func (r *Activation) AdmitForTest() { r.admitted.Store(true) }

func (ap *ActivePlugin) DeclareChecksForTest(v *packagefmt.Validation, checked *pluginfacility.Checks) {
	ap.validation = v
	ap.checked.Store(checked)
}

func (ap *ActivePlugin) RunsFromForTest(m Material) {
	ap.material, ap.ModelsDir = m, m.ModelsDir
	if ap.ModelsDir == "" || len(m.Models) == 0 {
		return
	}
	files := make(map[string]verifiedModel, len(m.Models))
	for _, d := range m.Models {
		fi, err := os.Lstat(modelFile(ap.ModelsDir, d))
		if err == nil && fi.Mode().IsRegular() && fi.Size() == d.Size {
			files[d.Name] = verifiedModel{sha256: d.SHA256, info: fi}
		}
	}
	ap.markVerifiedFiles(files)
}
