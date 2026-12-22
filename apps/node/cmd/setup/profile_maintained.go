//go:build aetherhub_maintained_windows

package main

import "sort"

const seedVoicePath = "voice/aetherhub-system-voice.exe"

func maintainedSeedInventory() []string {
	items := make([]string, 0, len(seedInventory))
	for _, path := range seedInventory {
		if path != "extract_espeak_windows.py" {
			items = append(items, path)
		}
	}
	items = append(items, seedVoicePath)
	items = append(items, maintainedExtraSeed...)
	sort.Strings(items)
	return items
}

// Maintained release candidate profile. Acquisition is explicit, uses exact
// official asset URLs, and does not reuse the older private RTX QA profile.
// Packaging this profile does not grant public release approval.
const windowsSystemSpeech = true
const pythonABIVersion = "313"
const expectedDownloadBytes = 71909745

func init() {
	seedInventory = maintainedSeedInventory()
	pythonAssets = []asset{
		{"python-3.13.17-embed-amd64.zip", "www.python.org", "https://www.python.org/ftp/python/3.13.17/python-3.13.17-embed-amd64.zip", "9e35319bffedab8b36ad44d8f377cb4f1733bcec257a0b6d04d94f01486ddb38", 11441267},
		{"numpy-2.5.5-cp313-cp313-win_amd64.whl", "files.pythonhosted.org", "https://files.pythonhosted.org/packages/45/74/bb9161943fb65caf24e4bb04c788f5c7815e6cb78ac595e7f46781033c82/numpy-2.5.5-cp313-cp313-win_amd64.whl", "e0608d1585557b68dcb6a70a41654f7536567960afad79d91752d2863b242b68", 12573354},
		{"opencv_python_headless-5.1.0.95-cp37-abi3-win_amd64.whl", "files.pythonhosted.org", "https://files.pythonhosted.org/packages/26/d1/a52c8d8e1cecf86725930170dfba1c7c1f59674ac8f131e96583aa41433d/opencv_python_headless-5.1.0.95-cp37-abi3-win_amd64.whl", "2fd11ce2e88feb28869ad5762a31546ce0062e7c55c130c425ccd3918a19e4fa", 47789463},
		{"tqdm-4.70.2-py3-none-any.whl", "files.pythonhosted.org", "https://files.pythonhosted.org/packages/62/3b/1be88874b4a3ba59026e1eb28bf3a1e9b56641162e86cbfd38baeb3282d9/tqdm-4.70.2-py3-none-any.whl", "5420da0446299e28e4ffacbf567e78f76c304202c830ce2d8333284137ec592e", 80326},
		{"colorama-0.4.6-py2.py3-none-any.whl", "files.pythonhosted.org", "https://files.pythonhosted.org/packages/d1/d6/3965ed04c63042e047cb6a3e6ed1a63a35087b6a609aa3a15ed8ac56c221/colorama-0.4.6-py2.py3-none-any.whl", "4f1d9991f5acc0ca119f9d443620b77f9d6b33703e51011c16baf57afb285fc6", 25335},
	}
}
