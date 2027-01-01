package usage

import (
	"strings"
	"time"
)

// ActiveCascade returns live turn/token telemetry scoped to cascadeID (used by /api/usage/active).
func (s *Store) ActiveCascade(cascadeID string) map[string]any {
	_, _ = s.SyncIncremental()
	cid := strings.TrimSpace(cascadeID)
	var metaMap map[string]AccountMeta
	var bindings map[string]string
	if cid != "" {
		metaMap, bindings = s.SyncSingleBrain(cid)
	} else {
		metaMap, bindings = s.SyncBrain()
	}
	s.mu.Lock()
	scanned := s.scanned[cid]
	var liveCopy *ActiveStreamState
	var activeStreamCount int
	var activeStreamsSummary []map[string]any
	var liveOutBytes, liveThinkBytes, maxLastChunkMs int64
	activeStreamCIDs := make(map[string]bool, len(s.cascadeStreams))
	for scid, sids := range s.cascadeStreams {
		if len(sids) > 0 {
			activeStreamCIDs[scid] = true
		}
	}
	nowMs := time.Now().UnixMilli()
	if cid != "" {
		ids := s.cascadeStreams[cid]
		activeStreamCount = len(ids)
		for _, sid := range ids {
			if lv := s.activeStreams[sid]; lv != nil {
				cp := *lv
				liveCopy = &cp
				liveOutBytes += lv.OutBytes
				liveThinkBytes += lv.ThinkBytes
				if lv.LastChunkMs > maxLastChunkMs {
					maxLastChunkMs = lv.LastChunkMs
				} else if lv.StartMs > maxLastChunkMs && maxLastChunkMs == 0 {
					maxLastChunkMs = lv.StartMs
				}
				activeStreamsSummary = append(activeStreamsSummary, map[string]any{
					"streamId":  lv.StreamID,
					"account":   lv.Account,
					"provider":  lv.Provider,
					"model":     DisplayModelName(lv.Model),
					"phase":     lv.Phase,
					"elapsedMs": nowMs - lv.StartMs,
				})
			}
		}
	} else {
		activeStreamCount = len(s.activeStreams)
		for _, lv := range s.activeStreams {
			if lv != nil {
				cp := *lv
				liveCopy = &cp
				liveOutBytes += lv.OutBytes
				liveThinkBytes += lv.ThinkBytes
				if lv.LastChunkMs > maxLastChunkMs {
					maxLastChunkMs = lv.LastChunkMs
				}
				activeStreamsSummary = append(activeStreamsSummary, map[string]any{
					"streamId":  lv.StreamID,
					"cascadeId": lv.CascadeID,
					"account":   lv.Account,
					"provider":  lv.Provider,
					"model":     DisplayModelName(lv.Model),
					"phase":     lv.Phase,
					"elapsedMs": nowMs - lv.StartMs,
				})
			}
		}
	}
	var memSessCopy *AuditSession
	if ms := s.byCascade[cid]; ms != nil {
		cp := *ms
		memSessCopy = &cp
	}
	lastAbort := s.lastAbortMap[cid]
	scannedSnap := make(map[string]*ScannedSession, len(s.scanned))
	for k, v := range s.scanned {
		scannedSnap[k] = v
	}

	var memTurns []TurnRecord
	var lastMem *TurnRecord
	for _, t := range s.turns {
		if cid == "" || t.CascadeID == cid {
			memTurns = append(memTurns, t)
			cp := t
			lastMem = &cp
		}
	}
	s.mu.Unlock()
	live := liveCopy
	memSess := memSessCopy

	turns, inpTok, cacheTok, outTok, thinkTok := 0, 0, 0, 0, 0
	var costUSD, saveUSD, tokPerSec, avgTPS, e2eTPS float64
	var ttftMs, ttftP50, lastDurMs, stallMs int64
	quarantinedCnt, ctxTok, ctxLimit := 0, 0, 1048576
	account, provider, model, title := "", "google_oauth", "", cid
	lastCacheStatus, lastCacheHitPct, lastCacheReadTok, lastPromptTok := "unknown", 0.0, 0, 0
	var lastPromptWallMs, lastToolExecMs int64
	var lastToolsCount int
	var lastRateQuality string
	var anomalies []CacheAnomaly
	var turnsList []ScannedTurn
	var ttfts []int64

	if scanned != nil {
		turnsList, ttfts = s.loadSessionTurns(cid, scanned, metaMap, bindings)
		turns = scanned.turnCount()
		if len(turnsList) > turns {
			turns = len(turnsList)
		}
		inpTok = scanned.TotalInput
		cacheTok = scanned.TotalCache
		outTok = scanned.TotalOutput
		thinkTok = scanned.TotalThoughts
		costUSD = scanned.TotalCost
		saveUSD = scanned.TotalSavings
		account = scanned.AccountEmail
		model = DisplayModelName(scanned.LastModel)
		title = scanned.Title
		ctxTok = scanned.LastContext
		ctxLimit = scanned.ContextLimit
		quarantinedCnt = scanned.QuarantinedCnt
		anomalies = scanned.Anomalies
		if len(ttfts) == 0 {
			ttfts = scanned.TTFTs
		}
		ttftP50 = computeMedianInt64(ttfts)
		if scanned.TimedOut > 0 && scanned.DecodeMs >= 200 {
			avgTPS = float64(int((float64(scanned.TimedOut)/(float64(scanned.DecodeMs)/1000.0))*10+0.5)) / 10.0
		}
		if scanned.TimedOut > 0 && scanned.E2EMs >= 200 {
			e2eTPS = float64(int((float64(scanned.TimedOut)/(float64(scanned.E2EMs)/1000.0))*10+0.5)) / 10.0
		} else {
			e2eTPS = avgTPS
		}
		if lastAbort == "" {
			lastAbort = scanned.LastAbort
		}
		var lt *ScannedTurn
		if len(turnsList) > 0 {
			lt = &turnsList[len(turnsList)-1]
		} else {
			lt = scanned.lastTurn()
		}
		if lt != nil {
			tokPerSec = lt.TokPerSec
			if tokPerSec == 0 {
				tokPerSec = lt.E2ETokPerSec
			}
			if tokPerSec == 0 {
				tokPerSec = avgTPS
			}
			ttftMs = lt.TTFTMs
			lastDurMs = lt.DurationMs
			lastPromptWallMs = lt.PromptWallMs
			lastToolExecMs = lt.ToolExecMs
			lastToolsCount = lt.ToolsCount
			lastRateQuality = lt.RateQuality
			stallMs = lt.ToolWaitMs
			lastCacheStatus = lt.CacheStatus
			lastCacheHitPct = lt.CacheHitPct
			lastCacheReadTok = lt.CacheReadTokens
			lastPromptTok = lt.InputTokens + lt.CacheReadTokens
		}
	} else if memSess != nil {
		turns = memSess.Turns
		inpTok = memSess.PromptTok
		cacheTok = memSess.CachedTok
		outTok = memSess.OutputTok
		costUSD = memSess.CostUSD
		account = memSess.Account
		model = DisplayModelName(memSess.Model)
		title = memSess.Title
		ctxTok = memSess.PromptTok + memSess.CachedTok
		if lastMem != nil {
			tokPerSec = float64(int(lastMem.TokPerSec*10+0.5)) / 10.0
			avgTPS = tokPerSec
			e2eTPS = avgTPS
			lastDurMs = lastMem.DurationMs
			lastPromptTok = lastMem.PromptTok + lastMem.CachedTok
			lastCacheReadTok = lastMem.CachedTok
			if lastPromptTok > 0 {
				lastCacheHitPct = float64(int(float64(lastCacheReadTok)*1000.0/float64(lastPromptTok)+0.5)) / 10.0
			}
			lastCacheStatus = strings.ToLower(lastMem.CacheStatus)
			if lastCacheStatus == "" {
				lastCacheStatus = "unknown"
			}
		}
		for idx, mt := range memTurns {
			pTot := mt.PromptTok + mt.CachedTok
			hit := 0.0
			if pTot > 0 {
				hit = float64(int(float64(mt.CachedTok)*1000.0/float64(pTot)+0.5)) / 10.0
			}
			cStat := strings.ToLower(mt.CacheStatus)
			if cStat == "" {
				if mt.CachedTok > 0 {
					cStat = "hit"
				} else if pTot < 1024 {
					cStat = "below_min"
				} else {
					cStat = "miss"
				}
			}
			tAcc := strings.TrimSpace(mt.Account)
			tDisp := ""
			if tAcc != "" && !strings.EqualFold(tAcc, "unbound") {
				_, tDisp, _ = resolveSessionAccountMeta(metaMap, tAcc)
			}
			tTPS := float64(int(mt.TokPerSec*10+0.5)) / 10.0
			turnsList = append(turnsList, ScannedTurn{
				StepIndex:           idx,
				UserStepIndex:       idx,
				TSMs:                mt.TS,
				AccountEmail:        tAcc,
				AccountDisplayEmail: tDisp,
				Provider:            mt.Provider,
				Model:               DisplayModelName(mt.Model),
				Steps:               1,
				InputTokens:         mt.PromptTok,
				CacheReadTokens:     mt.CachedTok,
				OutputTokens:        mt.OutputTok,
				ThoughtsTokens:      mt.ThoughtTok,
				CacheHitPct:         hit,
				CacheStatus:         cStat,
				TokPerSec:           tTPS,
				E2ETokPerSec:        tTPS,
				DurationMs:          mt.DurationMs,
				CostUSD:             mt.CostUSD,
			})
		}
	}

	if account == "" || account == "unbound" {
		if bAcc := bindings[cid]; bAcc != "" {
			account = bAcc
		} else if lastMem != nil && lastMem.Account != "" {
			account = lastMem.Account
		} else {
			for i := len(turnsList) - 1; i >= 0; i-- {
				if ta := strings.TrimSpace(turnsList[i].AccountEmail); ta != "" && !strings.EqualFold(ta, "unbound") {
					account = ta
					break
				}
			}
		}
	}
	if accMeta := lookupAccountMeta(metaMap, account); accMeta.Provider != "" {
		provider = accMeta.Provider
		if accMeta.ContextWindow > 0 {
			ctxLimit = accMeta.ContextWindow
		}
	}
	if live != nil {
		if live.Account != "" {
			account = live.Account
		}
		if live.Provider != "" {
			provider = live.Provider
		}
		if live.Model != "" {
			model = DisplayModelName(live.Model)
		}
	}
	promptTot := inpTok + cacheTok
	hitPct := 0.0
	if promptTot > 0 {
		hitPct = float64(int(float64(cacheTok)*1000.0/float64(promptTot)+0.5)) / 10.0
	}
	ctxTarget := readContextTargetSetting()
	ctxApplicable := provider == "" || provider == "google_oauth"
	var buckets []ScannedBucket
	if scanned != nil {
		buckets = scanned.Buckets
	}
	subagents := resolveBrainSubagents(brainDirPath(), cid, scannedSnap, bindings)
	var lastTranscriptMtimeMs int64
	if scanned != nil && scanned.MtimeMs > lastTranscriptMtimeMs {
		lastTranscriptMtimeMs = scanned.MtimeMs
	}
	hasAliveSubagent := false
	for _, sa := range subagents {
		if activeStreamCIDs[sa.SubagentID] || isAliveSubagentState(sa.State) {
			hasAliveSubagent = true
		}
		if ss := scannedSnap[sa.SubagentID]; ss != nil && ss.MtimeMs > lastTranscriptMtimeMs {
			lastTranscriptMtimeMs = ss.MtimeMs
		}
	}
	liveOutputTokens := int((liveOutBytes + liveThinkBytes + 3) / 4)
	watchdogExtendedMs := 0
	if activeStreamCount > 1 {
		watchdogExtendedMs = (activeStreamCount - 1) * 15000
		if watchdogExtendedMs > 45000 {
			watchdogExtendedMs = 45000
		}
	}
	bd := BuildSessionBreakdowns(turnsList, buckets, account, model, metaMap, memTurns, subagents)
	totalTokens := inpTok + cacheTok + outTok
	if totalTokens == 0 && bd.TotalTokens > 0 {
		totalTokens = bd.TotalTokens
	}
	accDisplay := ""
	if strings.TrimSpace(account) != "" {
		_, accDisplay, _ = resolveSessionAccountMeta(metaMap, account)
	}
	for i := range turnsList {
		ta := strings.TrimSpace(turnsList[i].AccountEmail)
		if ta == "" || strings.EqualFold(ta, "unbound") {
			if account != "" && !strings.EqualFold(account, "unbound") {
				turnsList[i].AccountEmail = account
				turnsList[i].AccountDisplayEmail = accDisplay
			}
		} else if strings.TrimSpace(turnsList[i].AccountDisplayEmail) == "" {
			_, disp, _ := resolveSessionAccountMeta(metaMap, ta)
			turnsList[i].AccountDisplayEmail = disp
		}
	}
	if anomalies == nil {
		anomalies = []CacheAnomaly{}
	}
	if turnsList == nil {
		turnsList = []ScannedTurn{}
	}
	lastAbort = FormatAbortReason(lastAbort)
	out := map[string]any{
		"ok":                      true,
		"cascadeId":               cid,
		"active":                  live != nil,
		"isStreaming":             live != nil,
		"turns":                   turns,
		"promptTokens":            inpTok,
		"cachedTokens":            cacheTok,
		"outputTokens":            outTok,
		"thoughtsTokens":          thinkTok,
		"totalTokens":             totalTokens,
		"costUsd":                 costUSD,
		"sessionCostUsd":          costUSD,
		"cacheHitPct":             hitPct,
		"cacheSavingsUsd":         saveUSD,
		"tokPerSec":               tokPerSec,
		"decodeTokPerSec":         avgTPS,
		"avgTokPerSec":            avgTPS,
		"e2eTokPerSec":            e2eTPS,
		"ttftMs":                  ttftMs,
		"ttftMedianMs":            ttftP50,
		"lastTurnDurationMs":      lastDurMs,
		"lastTurnPromptWallMs":    lastPromptWallMs,
		"lastTurnToolExecMs":      lastToolExecMs,
		"lastTurnToolsCount":      lastToolsCount,
		"lastTurnRateQuality":     lastRateQuality,
		"durationMs":              lastDurMs,
		"stallMs":                 stallMs,
		"quarantinedCount":        quarantinedCnt,
		"cacheStatus":             lastCacheStatus,
		"lastTurnCacheStatus":     lastCacheStatus,
		"lastTurnCacheHitPct":     lastCacheHitPct,
		"lastTurnCacheReadTokens": lastCacheReadTok,
		"lastTurnPromptTokens":    lastPromptTok,
		"account":                 account,
		"accountEmail":            account,
		"accountDisplayEmail":     accDisplay,
		"provider":                provider,
		"model":                   model,
		"title":                   title,
		"currentContextTokens":    ctxTok,
		"lastTurnContext":         ctxTok,
		"contextLimit":            ctxLimit,
		"contextTarget":           ctxTarget,
		"contextTargetApplicable": ctxApplicable,
		"cacheAnomalies":          anomalies,
		"subagents":               subagents,
		"subagentSummary":         bd.SubagentRollup,
		"combinedTokens":          bd.CombinedTokens,
		"combinedCostUsd":         bd.CombinedCostUSD,
		"accounts":                bd.Accounts,
		"models":                  bd.Models,
		"turnsList":               trimTurnsSubStepsForActive(turnsList, 35),
		"lastAbortReason":         lastAbort,
		"liveOutputBytes":         liveOutBytes,
		"liveThinkingBytes":       liveThinkBytes,
		"liveOutputTokens":        liveOutputTokens,
		"lastChunkAtMs":           maxLastChunkMs,
		"lastTranscriptMtimeMs":   lastTranscriptMtimeMs,
		"hasAliveSubagent":        hasAliveSubagent,
		"watchdogExtendedMs":      watchdogExtendedMs,
	}
	if live != nil {
		out["streamPhase"] = live.Phase
		out["liveElapsedMs"] = time.Now().UnixMilli() - live.StartMs
		out["activeStreamCount"] = activeStreamCount
		out["activeStreams"] = activeStreamsSummary
	} else {
		out["activeStreamCount"] = 0
	}
	return out
}

func isAliveSubagentState(state string) bool {
	switch strings.ToUpper(strings.TrimSpace(state)) {
	case "RUNNING", "IN_PROGRESS", "WORKING", "STARTING", "QUEUED", "ACTIVE", "PENDING":
		return true
	default:
		return false
	}
}
