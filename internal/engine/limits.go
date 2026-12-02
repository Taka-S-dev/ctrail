package engine

// 引数の値の上限のうち、呼ぶ側（CLI）が「上限で変えた」と言えるように外へ出すもの。
const (
	// SymMaxLimit は sym --limit の上限
	SymMaxLimit = 200
	// SearchMaxContext は search --context の上限
	SearchMaxContext = 8
	// LogsiteMaxLimit は logsite --limit の上限
	LogsiteMaxLimit = logsiteMaxLimit
	// ImpactMaxDepth は impact --depth の上限
	ImpactMaxDepth = impactMaxDepth
)
