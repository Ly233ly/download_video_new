package service

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// 打开目标（[04 §2.3.2] 的 `target`，两项都必填、不设默认值）。
const (
	OpenTargetFile   = "file"
	OpenTargetFolder = "folder"
)

// PlanOpen 打开计划的交付文件，或它所在的文件夹（[04 §2.3.2]、B-309）。
//
// 三条必须在这里做的判定（Handler 不重复判断）：
//   - 没有 `final_path` → `plan_file_missing`（B-403：不假装打开成功）；
//   - 路径不在「已完成」目录内 → `plan_file_not_owned`（不得打开任意路径）；
//   - 归属正确但文件被外部删掉 → `plan_file_missing`。
//
// **不修改任何计划状态**（[04 §2.3.2]）。返回实际使用的 target，供响应回填。
func (s *Service) PlanOpen(ctx context.Context, id, target string) (string, error) {
	plan, err := s.store.GetPlan(ctx, id)
	if err != nil {
		return "", mapStoreError(err)
	}
	if strings.TrimSpace(plan.FinalPath) == "" {
		return "", newError(CodePlanFileMissing, errors.New("计划没有交付文件"))
	}

	dirs, err := s.outputDirs(ctx)
	if err != nil {
		return "", newError(CodeOpenFolderUnavailable, err)
	}
	if !pathInside(dirs.Completed, plan.FinalPath) {
		return "", newError(CodePlanFileNotOwned, errors.New("交付文件不在已完成目录内"))
	}
	// 归属通过后再确认文件还在：explorer 对不存在的路径也会"成功"，
	// 所以必须在调用之前用 os.Stat 判掉（[05 §7.3] 的 plan_file_missing）。
	if _, statErr := os.Stat(plan.FinalPath); statErr != nil {
		return "", newError(CodePlanFileMissing, statErr)
	}

	openErr := s.openTarget(plan.FinalPath, target == OpenTargetFile)
	if openErr != nil {
		return "", newError(CodeOpenFolderUnavailable, openErr)
	}
	if target == OpenTargetFile {
		return OpenTargetFile, nil
	}
	return OpenTargetFolder, nil
}

// pathInside 判断 path 是否位于 root 之内（root 自身不算）。
//
// 用 filepath.Rel 而不是字符串前缀：`已完成2\` 不能算在 `已完成\` 里。
func pathInside(root, path string) bool {
	if strings.TrimSpace(root) == "" || strings.TrimSpace(path) == "" {
		return false
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return false
	}
	absPath, err := filepath.Abs(path)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(absRoot, absPath)
	if err != nil || rel == "." || rel == ".." {
		return false
	}
	return !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
