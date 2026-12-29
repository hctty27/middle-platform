// 生成跨平台一致的 Linux tar.gz 发布包，并显式写入 Unix 执行权限。
package main

import (
	"archive/tar"
	"compress/gzip"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func main() {
	source := flag.String("source", "", "构建暂存目录")
	output := flag.String("output", "", "目标 tar.gz 文件")
	flag.Parse()

	if *source == "" || *output == "" {
		fmt.Fprintln(os.Stderr, "用法: package-archive -source <dir> -output <file.tar.gz>")
		os.Exit(2)
	}
	if err := writeArchive(*source, *output); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func writeArchive(source, output string) (err error) {
	// 全量包与单模块包共用归档格式；单独发布管理端或运营分析前端时可以没有 bin 文件。
	hasExecutable := false
	for _, name := range []string{"config-center", "sdk-core", "sdk-service", "sdk-admin", "analytics-service", "analytics-backfill"} {
		info, statErr := os.Stat(filepath.Join(source, "bin", name))
		if errors.Is(statErr, os.ErrNotExist) {
			continue
		}
		if statErr != nil {
			return fmt.Errorf("读取可执行文件 %s 失败: %w", name, statErr)
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("可执行文件 %s 不是普通文件", name)
		}
		hasExecutable = true
	}
	if !hasExecutable {
		hasFrontend := false
		for _, rel := range []string{filepath.Join("admin", "index.html"), filepath.Join("analytics-web", "index.html")} {
			info, statErr := os.Stat(filepath.Join(source, rel))
			if statErr == nil && info.Mode().IsRegular() {
				hasFrontend = true
				break
			}
		}
		if !hasFrontend {
			return errors.New("发布包至少需要一个 Go 可执行文件、admin/index.html 或 analytics-web/index.html")
		}
	}

	dst, err := os.CreateTemp(filepath.Dir(output), ".middle-platform-*.tar.gz.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(dst.Name())

	gz := gzip.NewWriter(dst)
	tw := tar.NewWriter(gz)
	writeErr := writeContents(tw, source)
	closeErr := errors.Join(tw.Close(), gz.Close(), dst.Close())
	if err = errors.Join(writeErr, closeErr); err != nil {
		return err
	}

	// Windows 不允许 Rename 覆盖已存在的目标文件；新包完整写入后才替换。
	if err := os.Remove(output); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return os.Rename(dst.Name(), output)
}

func writeContents(writer *tar.Writer, source string) error {
	for _, root := range []string{"bin", "sql", "clickhouse", "admin", "analytics-web"} {
		dir := filepath.Join(source, root)
		if _, err := os.Stat(dir); errors.Is(err, os.ErrNotExist) {
			continue
		} else if err != nil {
			return err
		}
		if err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			relative, err := filepath.Rel(source, path)
			if err != nil {
				return err
			}
			name := filepath.ToSlash(relative)
			// 使用固定的非零时间戳，保持可复现并避免旧版 GNU tar 的时间戳警告。
			header := &tar.Header{
				Name:    name,
				Mode:    0o644,
				ModTime: time.Date(2000, time.January, 1, 0, 0, 0, 0, time.UTC),
			}
			if entry.IsDir() {
				header.Name += "/"
				header.Typeflag = tar.TypeDir
				header.Mode = 0o755
				return writer.WriteHeader(header)
			}
			if !entry.Type().IsRegular() {
				return fmt.Errorf("不支持的非常规文件: %s", path)
			}
			info, err := entry.Info()
			if err != nil {
				return err
			}
			header.Typeflag = tar.TypeReg
			header.Size = info.Size()
			if strings.HasPrefix(name, "bin/") {
				header.Mode = 0o755
			}
			if err := writer.WriteHeader(header); err != nil {
				return err
			}
			file, err := os.Open(path)
			if err != nil {
				return err
			}
			_, copyErr := io.Copy(writer, file)
			return errors.Join(copyErr, file.Close())
		}); err != nil {
			return err
		}
	}
	return nil
}