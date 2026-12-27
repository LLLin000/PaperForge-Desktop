package uikit

import "strings"

// FriendlyError turns raw Go/Rust/OS errors into a calm scholarly Chinese message
// following AsterLab DESIGN_SYSTEM.md §5:
//
//	"发生了什么 + 本地文献库是否安全 + 下一步点哪里"
func FriendlyError(err error) string {
	if err == nil {
		return ""
	}
	raw := strings.ToLower(strings.TrimSpace(err.Error()))
	switch {
	case strings.Contains(raw, "executable file not found"),
		strings.Contains(raw, "no such file or directory") && strings.Contains(raw, "paperforge"):
		return "未检测到本地 PaperForge 引擎组件，现有文献库数据不受影响；请在设置中检查伴生引擎路径。"
	case strings.Contains(raw, "connection refused"),
		strings.Contains(raw, "connectex"),
		strings.Contains(raw, "dial unix"):
		return "本地协作通道暂未连通，本地文献与笔记均已安全保留；可改用剪贴板复制或重新连接宿主。"
	case strings.Contains(raw, "sqlite_busy"),
		strings.Contains(raw, "database is locked"):
		return "文献库正在被另一进程写入，数据安全无损；请稍候片刻后重试。"
	case strings.Contains(raw, "unauthorized"),
		strings.Contains(raw, "401"):
		return "本地连接凭证已刷新，请重新触发一次宿主协作以自动同步新会话。"
	case strings.Contains(raw, "deadline exceeded"),
		strings.Contains(raw, "timeout"):
		return "本地引擎响应超时，文献库数据完好；请重试或在健康诊断中查看引擎状态。"
	case strings.Contains(raw, "context canceled"),
		strings.Contains(raw, "cancelled"):
		return "当前操作已取消，未对文献库产生写入。"
	default:
		return "操作未能完成，本地文献库数据安全未受影响；请稍后重试或查看运行诊断。"
	}
}
