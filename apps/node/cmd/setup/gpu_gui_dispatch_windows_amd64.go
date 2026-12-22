//go:build !aetherhub_gpu_setup_gui && !aetherhub_cuda_single_setup && !aetherhub_cuda_single_bundle

package main

// A GUI-tagged Windows build without the maintained profile deliberately does
// not get an entrypoint, rather than silently packaging the historical CLI.
func setupEntry() { setupCLI() }
