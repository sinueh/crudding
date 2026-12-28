package template

import (
	"archive/zip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/sinueh/crudding/internal/command"
)

// Export empacota o template name num .zip, dentro de uma pasta <name>/. Sem
// dest, grava ./<name>.zip; se dest for uma pasta, <dest>/<name>.zip. Nunca
// sobrescreve um arquivo.
func Export(name, dest string) (string, error) {
	source, err := find(name)
	if err != nil {
		return "", err
	}
	if dest == "" {
		dest = "."
	}
	if info, err := os.Stat(dest); err == nil && info.IsDir() {
		dest = filepath.Join(dest, name+".zip")
	}
	if dest, err = filepath.Abs(dest); err != nil {
		return "", fmt.Errorf("resolver destino: %w", err)
	}
	if rel, err := filepath.Rel(source, dest); err == nil && filepath.IsLocal(rel) {
		return "", fmt.Errorf("o arquivo exportado não pode ficar dentro do template (%s)", source)
	}
	file, err := os.OpenFile(dest, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if errors.Is(err, fs.ErrExist) {
		return "", fmt.Errorf("%s já existe", dest)
	}
	if err != nil {
		return "", fmt.Errorf("criar %s: %w", dest, err)
	}
	if err := errors.Join(writeZip(file, os.DirFS(source), name), file.Close()); err != nil {
		_ = os.Remove(dest)
		return "", fmt.Errorf("exportar o template %s: %w", name, err)
	}
	return dest, nil
}

// writeZip grava todo o conteúdo de templates em w sob a pasta prefix/.
// Symlinks e arquivos especiais são recusados.
func writeZip(w io.Writer, templates fs.FS, prefix string) error {
	archive := zip.NewWriter(w)
	err := fs.WalkDir(templates, ".", func(rel string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if !info.IsDir() && !info.Mode().IsRegular() {
			return fmt.Errorf("%s não é um arquivo comum", rel)
		}
		header, err := zip.FileInfoHeader(info)
		if err != nil {
			return err
		}
		header.Name = prefix
		if rel != "." {
			header.Name = prefix + "/" + rel
		}
		if info.IsDir() {
			header.Name += "/"
		} else {
			header.Method = zip.Deflate
		}
		writer, err := archive.CreateHeader(header)
		if err != nil || info.IsDir() {
			return err
		}
		src, err := templates.Open(rel)
		if err != nil {
			return err
		}
		defer src.Close()
		_, err = io.Copy(writer, src)
		return err
	})
	if err != nil {
		return err
	}
	return archive.Close()
}

// Import instala um .zip como template. O nome é o da pasta raiz do .zip ou, se
// os arquivos estiverem soltos, o do próprio .zip.
func Import(zipPath string) (Info, command.Result, error) {
	archive, err := zip.OpenReader(zipPath)
	if err != nil {
		return Info{}, command.Result{}, fmt.Errorf("abrir %s: %w", zipPath, err)
	}
	defer archive.Close()
	tmp, err := os.MkdirTemp("", "crudding-import-*")
	if err != nil {
		return Info{}, command.Result{}, fmt.Errorf("criar pasta temporária: %w", err)
	}
	defer os.RemoveAll(tmp)

	found := false
	for _, entry := range archive.File {
		rel := strings.TrimSuffix(entry.Name, "/")
		if !fs.ValidPath(rel) || rel == "." || !filepath.IsLocal(filepath.FromSlash(rel)) {
			return Info{}, command.Result{}, fmt.Errorf("caminho %q inválido no .zip", entry.Name)
		}
		target, info := filepath.Join(tmp, filepath.FromSlash(rel)), entry.FileInfo()
		switch {
		case info.IsDir():
			err = os.MkdirAll(target, 0o755)
		case !info.Mode().IsRegular():
			err = errors.New("não é um arquivo comum")
		default:
			found = true
			err = extractZipFile(entry, target, 0o644|info.Mode().Perm()&0o111)
		}
		if err != nil {
			return Info{}, command.Result{}, fmt.Errorf("extrair %s: %w", rel, err)
		}
	}
	if !found {
		return Info{}, command.Result{}, fmt.Errorf("%s não tem arquivos", zipPath)
	}
	if top := detectZipTopDir(archive.File); top != "" {
		return Save(filepath.Join(tmp, top), top)
	}
	return Save(tmp, strings.TrimSuffix(filepath.Base(zipPath), filepath.Ext(zipPath)))
}

// detectZipTopDir devolve a pasta que contém tudo, ou "".
func detectZipTopDir(files []*zip.File) string {
	var topDir string
	for _, entry := range files {
		rel := strings.TrimSuffix(entry.Name, "/")
		first, _, hasSlash := strings.Cut(rel, "/")
		if !hasSlash && !entry.FileInfo().IsDir() {
			return ""
		}
		if first == "" {
			return ""
		}
		if topDir == "" {
			topDir = first
		} else if first != topDir {
			return ""
		}
	}
	return topDir
}

func extractZipFile(entry *zip.File, target string, mode fs.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	rc, err := entry.Open()
	if err != nil {
		return err
	}
	defer rc.Close()

	out, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, rc); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}
