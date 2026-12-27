package sh.kavi.fasttravel.ui

import android.app.Application
import android.content.SharedPreferences
import android.util.Log
import androidx.lifecycle.AndroidViewModel
import androidx.lifecycle.viewModelScope
import sh.kavi.fasttravel.core.ChipRanking
import sh.kavi.fasttravel.core.Command
import sh.kavi.fasttravel.core.CommandParser
import sh.kavi.fasttravel.core.CommandType
import sh.kavi.fasttravel.core.DeviceType
import sh.kavi.fasttravel.core.FastTravelConfig
import sh.kavi.fasttravel.core.Frecency
import sh.kavi.fasttravel.core.Group
import sh.kavi.fasttravel.core.InstalledApp
import sh.kavi.fasttravel.core.InstalledAppResolver
import sh.kavi.fasttravel.core.Lucky
import sh.kavi.fasttravel.core.LuckyRedirectResolver
import sh.kavi.fasttravel.core.ParseInput
import sh.kavi.fasttravel.core.ParseOutput
import sh.kavi.fasttravel.core.Suggestion
import sh.kavi.fasttravel.core.SuggestionProvider
import sh.kavi.fasttravel.core.installedAppId
import sh.kavi.fasttravel.core.isInstalledAppId
import sh.kavi.fasttravel.core.parseInstalledAppId
import sh.kavi.fasttravel.core.resolveIconUrl
import sh.kavi.fasttravel.data.AutoIgnoreStore
import sh.kavi.fasttravel.data.ConfigRepository
import sh.kavi.fasttravel.data.LocalIgnoreStore
import sh.kavi.fasttravel.data.SearchHistory
import sh.kavi.fasttravel.data.ThemePreferences
import kotlinx.coroutines.CoroutineDispatcher
import sh.kavi.fasttravel.data.withIgnoreAdded
import sh.kavi.fasttravel.localsearch.buildLocalSearchRequest
import sh.kavi.fasttravel.localsearch.datePresetToRange
import sh.kavi.fasttravel.localsearch.hasMore
import sh.kavi.fasttravel.localsearch.nextPage
import sh.kavi.fasttravel.localsearch.shouldInterceptLocalSearch
import sh.kavi.fasttravel.localsearch.toggleType
import sh.kavi.fasttravel.localsearch.index.DateRange
import sh.kavi.fasttravel.localsearch.index.FileResult
import sh.kavi.fasttravel.localsearch.index.FileType
import sh.kavi.fasttravel.localsearch.index.MediaStoreSearcher
import sh.kavi.fasttravel.localsearch.index.hasLocalSearchPermission
import sh.kavi.fasttravel.localsearch.settings.configHasSTrigger
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import org.json.JSONArray

// Mirrors the scheme guard in newtab.ts's handleLuckySearch.
private val LUCKY_URL_SCHEME_RE = Regex("^https?:", RegexOption.IGNORE_CASE)

/** Pause after the last keystroke before a local file search runs. */
private const val LOCAL_SEARCH_TYPE_AHEAD_MS = 250L

sealed class SearchState {
    data object Idle : SearchState()
    data class TypoSuggestion(val typo: ParseOutput.TypoResult) : SearchState()
    data class Navigate(val url: String) : SearchState()
    data class LocalSearchResults(
        val query: String,
        val results: List<FileResult> = emptyList(),
        val total: Int = 0,
        val isLoading: Boolean = true,
        val isLoadingMore: Boolean = false,
        val currentPage: Int = 0,
        val error: String? = null,
        val needsPermission: Boolean = false,
        /** True when the MediaStore candidate set was capped — total is a lower bound. */
        val degraded: Boolean = false,
    ) : SearchState()
}

/**
 * Immutable snapshot of all toolbar control states for the local-search results screen.
 * Kept separate from [SearchState.LocalSearchResults] so the view toggle can update without
 * triggering a re-search (re-renders current results in the chosen layout only).
 */
data class LocalSearchToolbarState(
    val queryMode: String = "simple",
    val sortField: String = "",
    val sortDir: String = "",
    val view: String = "list",
    val filterTypes: List<String> = emptyList(),
    val filterDatePreset: String = "any",
    val filterPathPrefix: String = "",
    val filterTitleOnly: Boolean = false,
    val caseSensitive: Boolean = false,
    val exactPhrase: Boolean = false,
)

class SearchViewModel @JvmOverloads constructor(
    application: Application,
    /** Disk + network work: asset JSON, cached config parse, remote fetch. */
    private val io: CoroutineDispatcher = Dispatchers.IO,
    /** CPU + PackageManager work: history resolution, chip ranking, installed-app
     *  lookups and icon loads. Both dispatchers are injectable so unit tests can
     *  run the whole startup pipeline on a TestDispatcher. */
    private val work: CoroutineDispatcher = Dispatchers.Default,
    /** Blocking lucky-URL resolver, run on [io]. Injectable so unit tests never
     *  hit the network. */
    private val resolveLuckyUrl: (String) -> String = LuckyRedirectResolver::resolve,
) : AndroidViewModel(application) {

    private val configRepository = ConfigRepository(application, io)
    private val searchHistory = SearchHistory(application)
    private val themePrefs = ThemePreferences(application)

    private val _query = MutableStateFlow("")
    val query: StateFlow<String> = _query.asStateFlow()

    private val _suggestions = MutableStateFlow<List<Suggestion>>(emptyList())
    val suggestions: StateFlow<List<Suggestion>> = _suggestions.asStateFlow()

    private val _searchState = MutableStateFlow<SearchState>(SearchState.Idle)
    val searchState: StateFlow<SearchState> = _searchState.asStateFlow()

    private val _localSearchToolbarState = MutableStateFlow(LocalSearchToolbarState())
    val localSearchToolbarState: StateFlow<LocalSearchToolbarState> = _localSearchToolbarState.asStateFlow()

    private var config: FastTravelConfig? = null
    private var suggestionJob: Job? = null
    private var installedAppsJob: Job? = null
    private var chipJob: Job? = null
    private var luckyJob: Job? = null
    private var localSearchJob: Job? = null
    private var localSearchTypeAheadJob: Job? = null
    private var lastLocalSearchQuery: String = ""

    private val _chipItems = MutableStateFlow<List<ChipItem>>(emptyList())
    val chipItems: StateFlow<List<ChipItem>> = _chipItems.asStateFlow()

    private val _installedApps = MutableStateFlow<List<InstalledApp>>(emptyList())
    val installedApps: StateFlow<List<InstalledApp>> = _installedApps.asStateFlow()

    /** commandId -> group color hex. Built once from the loaded config. */
    private val _groupColorMap = MutableStateFlow<Map<String, String>>(emptyMap())
    val groupColorMap: StateFlow<Map<String, String>> = _groupColorMap.asStateFlow()

    val shortcutRows: Int
        get() = themePrefs.shortcutRows

    /**
     * Listens for shortcut-row changes coming from Settings and refreshes the chip
     * list so the grid resizes immediately without requiring an activity restart.
     */
    private val prefsListener =
        SharedPreferences.OnSharedPreferenceChangeListener { _, key ->
            if (key == "shortcut_rows" || key == ThemePreferences.KEY_INSTALLED_APPS_ENABLED) {
                updateChipCommands()
            }
            // Toggling installed apps changes whether app launches show under "Recent".
            if (key == ThemePreferences.KEY_INSTALLED_APPS_ENABLED && _query.value.isBlank()) {
                refreshRecent()
            }
        }

    // Auto-ignore tracking for false positive typos
    private val autoIgnoreStore = AutoIgnoreStore(application)

    // User's device-local permanent ignore list (kept out of the config so it
    // never dirties it / pauses remote auto-refresh).
    private val localIgnoreStore = LocalIgnoreStore(application)

    init {
        // Load persisted toolbar state so controls reflect saved prefs on open.
        // Bug B: remap stored "created" sort to "" (relevance) — created sort is removed.
        val storedSortField = themePrefs.localSearchSortField.let { if (it == "created") "" else it }
        _localSearchToolbarState.value = LocalSearchToolbarState(
            queryMode = themePrefs.localSearchQueryMode,
            sortField = storedSortField,
            sortDir = themePrefs.localSearchSortDir,
            view = themePrefs.localSearchView,
            filterTypes = themePrefs.localSearchFilterTypes,
            filterDatePreset = themePrefs.localSearchFilterDatePreset,
            filterPathPrefix = themePrefs.localSearchFilterPathPrefix,
            filterTitleOnly = themePrefs.localSearchFilterTitleOnly,
            caseSensitive = themePrefs.localSearchCaseSensitive,
            exactPhrase = themePrefs.localSearchExactPhrase,
        )

        themePrefs.registerListener(prefsListener)

        // Keep the main thread free during launch. viewModelScope is
        // Main.immediate, so everything in this block that isn't explicitly
        // moved to [io]/[work] runs synchronously on the UI thread. Before this
        // was restructured, that meant ~60KB of asset JSON, the ~40KB cached
        // config parse + validation, the history parse and — worst of all — a
        // queryIntentActivities sweep with label + icon loads for every launcher
        // app (InstalledAppResolver) all ran on Main. On a cold process that is
        // hundreds of milliseconds, and whenever the config cache had expired it
        // landed the moment the network fetch returned: right in the middle of
        // the keyboard-open animation, which is the intermittent launch stutter.
        viewModelScope.launch {
            withContext(io) {
                loadCommonWords(application)
                loadTlds(application)
            }
            // Serve whatever config we already have — even one past its refresh
            // interval — so the Recent list and chips never wait on the network.
            val initial = configRepository.getConfig(allowStale = true)
            applyConfig(initial)
            // Then refresh in the background. Only re-derive UI state when the
            // remote actually changed (data-class equality): a no-op refresh must
            // not cause a recomposition burst mid-animation.
            val expired = withContext(io) { configRepository.needsRemoteRefresh() }
            if (expired) {
                configRepository.refreshRemote()?.let { fresh ->
                    if (fresh != initial) applyConfig(fresh)
                }
            }
        }
    }

    /**
     * Derive every config-dependent piece of UI state on [work] and publish it on
     * the caller's (Main) context. The "Recent" list is only touched while the
     * search bar is empty so an in-flight query's suggestions aren't clobbered.
     */
    private suspend fun applyConfig(cfg: FastTravelConfig) {
        chipJob?.cancel()
        val colors = buildGroupColorMap(cfg.groups)
        val (recent, chips) = withContext(work) {
            val recent = if (_query.value.isBlank()) getHistorySuggestions(cfg) else null
            recent to computeChipItems(cfg)
        }
        config = cfg
        _groupColorMap.value = colors
        // Populate history suggestions immediately so the focused-empty state
        // shows the "Recent" list on first open without requiring a keystroke.
        if (recent != null && _query.value.isBlank()) _suggestions.value = recent
        _chipItems.value = chips
    }

    /** Recompute the "Recent" list off the main thread and publish it if the bar is still empty. */
    private fun refreshRecent() {
        val cfg = config ?: return
        viewModelScope.launch {
            val recent = withContext(work) { getHistorySuggestions(cfg) }
            if (_query.value.isBlank()) _suggestions.value = recent
        }
    }

    override fun onCleared() {
        themePrefs.unregisterListener(prefsListener)
        super.onCleared()
    }

    private fun buildGroupColorMap(
        groups: List<Group>,
        inherited: String? = null,
    ): Map<String, String> {
        val result = mutableMapOf<String, String>()
        for (group in groups) {
            val effective = group.color ?: inherited
            for (cmd in group.commands) {
                if (effective != null) result[cmd.id] = effective
            }
        }
        return result
    }

    /** Build a view of [cfg] where ignoreList is the effective list (permanent
     *  entries + active non-DNI candidates at/above the threshold). */
    private fun effectiveConfig(cfg: FastTravelConfig): FastTravelConfig {
        val effective = sh.kavi.fasttravel.core.effectiveIgnoreList(
            permanent = cfg.ignoreList,
            local = localIgnoreStore.all(),
            candidates = autoIgnoreStore.all(),
            threshold = themePrefs.autoIgnoreThreshold,
        )
        return cfg.copy(ignoreList = effective)
    }

    private fun updateChipCommands() {
        val cfg = config ?: return
        chipJob?.cancel()
        chipJob = viewModelScope.launch {
            val items = withContext(work) { computeChipItems(cfg) }
            _chipItems.value = items
        }
    }

    /**
     * Rank the shortcut chips. Parses the history JSON and, for launched-app chips,
     * hits PackageManager for labels + icons — always call this on [work].
     */
    private fun computeChipItems(cfg: FastTravelConfig): List<ChipItem> {
        val standardCommands = flattenCommands(cfg.groups).filter { it.type == CommandType.Standard }

        // ~4 chips per row fits the Figma spec's pill grid.
        val targetCount = (shortcutRows * 4).coerceAtLeast(4)

        // Rank commands and (when enabled) launched installed apps together by frecency;
        // empty history falls back to config order. Command frecency is shared with the
        // extension via shared/test-fixtures/frecency.fixtures.json.
        val rawHistory = searchHistory.getHistory()
        val history = rawHistory.map {
            Frecency.HistoryEntry(it.commandId, it.timestamp)
        }
        val appsEnabled = themePrefs.installedAppsEnabled
        val rankedIds = ChipRanking.rankedIds(
            commandIds = standardCommands.map { it.id },
            history = history,
            now = System.currentTimeMillis(),
            includeApps = appsEnabled,
            limit = targetCount,
        )
        val byId = standardCommands.associateBy { it.id }

        // No app chips (cold start or toggle off): no PackageManager work needed.
        if (rankedIds.none { isInstalledAppId(it) }) {
            return rankedIds.mapNotNull { id -> byId[id]?.let { ChipItem.Cmd(it) } }
        }

        // Most-recent stored label per app id, used as the chip label (and the placeholder
        // label while the app is uninstalled). rawHistory is newest-first.
        val appLabels = HashMap<String, String>()
        for (h in rawHistory) {
            val c = h.commandId
            if (isInstalledAppId(c) && c !in appLabels) appLabels[c!!] = h.query
        }

        return rankedIds.mapNotNull { id ->
            if (isInstalledAppId(id)) {
                val (pkg, activity) = parseInstalledAppId(id) ?: return@mapNotNull null
                // Keep ranking a launched app even while uninstalled (placeholder
                // icon); the chip toasts if it's still gone when tapped.
                val app = InstalledAppResolver.resolveForHistory(
                    getApplication(), pkg, activity, appLabels[id] ?: pkg,
                )
                ChipItem.App(app)
            } else {
                byId[id]?.let { ChipItem.Cmd(it) }
            }
        }
    }

    /**
     * Record an installed-app launch in history (under its [installedAppId]) so it surfaces
     * in "Recent" and ranks into the shortcut chips. The Activity performs the actual launch.
     */
    fun recordAppLaunch(app: InstalledApp) {
        searchHistory.addEntry(app.label, installedAppId(app.packageName, app.activityName))
        updateChipCommands()
    }

    /**
     * Reset transient search state back to a cold-open state, synchronously.
     *
     * The query + suggestions live in this retained (activity-scoped) ViewModel and,
     * with the launcher's `singleTask` mode, survive the app being backgrounded to
     * open another app. Without this reset, relaunching flashes the previous query +
     * its stale Google suggestions for ~1s before the post-resume effect clears them.
     * Called from the Activity's `onStop()` so the state is already clean on the next
     * resume's first frame (no flash). Suggestions are restored to the "Recent" list
     * immediately (no debounce) so the resumed empty state matches a cold open.
     *
     * This deliberately stays synchronous on the caller's thread: it runs while the
     * app is off-screen (nothing to jank) and by then every cache it touches —
     * SharedPreferences, the installed-app list, PackageManager's icon cache — is
     * warm, so it's a few milliseconds. The cold-cache work lives in [applyConfig].
     */
    fun resetForFreshStart() {
        suggestionJob?.cancel()
        installedAppsJob?.cancel()
        _query.value = ""
        _searchState.value = SearchState.Idle
        _installedApps.value = emptyList()
        _suggestions.value = config?.let { getHistorySuggestions(it) } ?: emptyList()
    }

    private fun flattenCommands(groups: List<Group>): List<Command> = groups.flatMap { it.commands }

    /**
     * Return commands whose primary trigger starts with the first token of [query]
     * (case-insensitive) but whose trigger isn't an exact match (that case is already
     * represented by the matched-command chip). Limited to 5 results.
     *
     * Only fires when [query] has a single token, so typing "yt cats" returns an
     * empty list even though "yt" is a prefix of "yt".
     */
    fun commandsMatchingPrefix(query: String): List<Command> {
        val cfg = config ?: return emptyList()
        val trimmed = query.trim()
        if (trimmed.isEmpty()) return emptyList()
        val tokens = trimmed.split(Regex("\\s+"))
        if (tokens.size != 1) return emptyList()
        val prefix = tokens[0].lowercase()
        return flattenCommands(cfg.groups).asSequence()
            .filter { it.type == CommandType.Standard }
            .mapNotNull { cmd ->
                val trig = cmd.triggers.firstOrNull()?.lowercase() ?: return@mapNotNull null
                if (trig == prefix) null
                else if (trig.startsWith(prefix)) cmd
                else null
            }
            .take(5)
            .toList()
    }

    /**
     * Look up a Command by its trigger string for favicon resolution.
     */
    fun findCommandByTrigger(trigger: String): Command? {
        val cfg = config ?: return null
        val triggerMap = CommandParser.buildTriggerMap(cfg)
        return triggerMap[trigger.lowercase()]
    }

    /**
     * Return the matched Command and the trigger the user typed (if any).
     * Used to render the matched-command chip row in the typing state.
     */
    fun matchCommandForQuery(rawQuery: String): Pair<Command, String>? {
        val cfg = config ?: return null
        val trimmed = rawQuery.trim()
        if (trimmed.isEmpty()) return null
        val tokens = trimmed.split(Regex("\\s+"))
        val firstToken = tokens.first().lowercase()
        val hasArgs = tokens.size > 1
        val triggerMap = CommandParser.buildTriggerMap(cfg)
        val command = triggerMap[firstToken] ?: return null
        // Redirect-type commands don't trigger when args follow — don't misleadingly
        // show the matched-command chip in that case.
        if (command.type == CommandType.Redirect && hasArgs) return null
        return Pair(command, firstToken)
    }

    private fun loadCommonWords(application: Application) {
        try {
            val json = application.assets.open("common-words.json")
                .bufferedReader()
                .use { it.readText() }
            val arr = JSONArray(json)
            val words = mutableSetOf<String>()
            for (i in 0 until arr.length()) {
                words.add(arr.getString(i))
            }
            CommandParser.setCommonWords(words)
        } catch (_: Exception) {
            // Common words file not available, continue without it
        }
    }

    private fun loadTlds(application: Application) {
        try {
            val json = application.assets.open("tlds.json")
                .bufferedReader()
                .use { it.readText() }
            val arr = JSONArray(json)
            val tlds = mutableSetOf<String>()
            for (i in 0 until arr.length()) {
                tlds.add(arr.getString(i))
            }
            CommandParser.setTlds(tlds)
        } catch (e: Exception) {
            // TLD list not available; URL detection falls back to search
            Log.w("SearchViewModel", "Failed to load tlds.json; URL detection disabled", e)
        }
    }

    fun onQueryChanged(newQuery: String) {
        _query.value = newQuery
        localSearchJob?.cancel()
        localSearchTypeAheadJob?.cancel()

        val cfg = config

        // Local file search runs as you type: once the text is "s <something>",
        // results follow the query after a short pause, and the results already
        // on screen stay there meanwhile instead of flashing back to the launcher.
        val typeAhead = cfg?.let {
            shouldInterceptLocalSearch(
                input = newQuery,
                enabled = themePrefs.localSearchEnabled,
                configHasS = configHasSTrigger(it),
            )
        }
        if (typeAhead != null && typeAhead.intercept && typeAhead.query.isNotBlank()) {
            _suggestions.value = emptyList()
            _installedApps.value = emptyList()
            installedAppsJob?.cancel()
            localSearchTypeAheadJob = viewModelScope.launch {
                delay(LOCAL_SEARCH_TYPE_AHEAD_MS)
                handleLocalSearch(typeAhead.query)
            }
            return
        }
        _searchState.value = SearchState.Idle
        // When user commits to a command ("trigger "), stale Google suggestions from
        // the prefix-matching phase must clear immediately — otherwise the 200ms
        // debounce leaves results like "gdrive, gdc" on screen after "gd " is typed.
        if (cfg != null) {
            val trimmed = newQuery.trim()
            val tokens = if (trimmed.isEmpty()) emptyList() else trimmed.split(Regex("\\s+"))
            val firstToken = tokens.firstOrNull()?.lowercase()
            val matched = firstToken?.let { CommandParser.buildTriggerMap(cfg)[it] }
            val hasArgs = tokens.size > 1
            if (matched != null && newQuery.endsWith(" ") && !hasArgs) {
                _suggestions.value = emptyList()
            }
        }

        installedAppsJob?.cancel()
        if (newQuery.isBlank() || !themePrefs.installedAppsEnabled) {
            _installedApps.value = emptyList()
        } else {
            installedAppsJob = viewModelScope.launch {
                // Debounce + dedupe to stop the per-keystroke icon flicker when the
                // result set hasn't actually changed.
                delay(120)
                val results = withContext(work) {
                    InstalledAppResolver.query(getApplication(), newQuery)
                }
                val currentKey = _installedApps.value.map { it.packageName to it.activityName }
                val newKey = results.map { it.packageName to it.activityName }
                if (currentKey != newKey) {
                    _installedApps.value = results
                }
            }
        }

        suggestionJob?.cancel()
        suggestionJob = viewModelScope.launch {
            delay(200)
            val resolved = config ?: return@launch
            if (newQuery.isBlank()) {
                // Resolving app rows touches PackageManager (labels + icons) — off Main.
                _suggestions.value = withContext(work) { getHistorySuggestions(resolved) }
                return@launch
            }
            val trimmed = newQuery.trim()
            val tokens = trimmed.split(Regex("\\s+"))
            val firstToken = tokens.first().lowercase()
            val matched = CommandParser.buildTriggerMap(resolved)[firstToken]
            val hasArgs = tokens.size > 1
            // "trigger " with no argument → nothing to suggest. Prevents the default
            // API from auto-completing the trigger itself (gdc, gdrive, …).
            if (matched != null && !hasArgs && newQuery.endsWith(" ")) {
                _suggestions.value = emptyList()
                return@launch
            }
            try {
                _suggestions.value = SuggestionProvider.fetchSuggestions(newQuery, resolved)
            } catch (_: Exception) {
                _suggestions.value = emptyList()
            }
        }
    }

    private fun getHistorySuggestions(config: FastTravelConfig): List<Suggestion> {
        val history = searchHistory.getHistory()
        if (history.isEmpty()) return emptyList()

        val appsEnabled = themePrefs.installedAppsEnabled
        val triggerMap = CommandParser.buildTriggerMap(config)
        return history.distinctBy { it.query }
            // Hide installed-app launches from "Recent" when the feature is off.
            .filter { appsEnabled || !isInstalledAppId(it.commandId) }
            .take(10)
            .mapNotNull { entry ->
                val cid = entry.commandId
                if (isInstalledAppId(cid)) {
                    val (pkg, activity) = parseInstalledAppId(cid!!) ?: return@mapNotNull null
                    // Keep showing a launched app even while it's uninstalled (it may be
                    // reinstalled). resolveForHistory falls back to a placeholder icon; the
                    // launch site toasts if it's still gone when tapped.
                    val app = InstalledAppResolver.resolveForHistory(getApplication(), pkg, activity, entry.query)
                    Suggestion(
                        text = entry.query,
                        displayText = app.label,
                        isHistory = true,
                        installedApp = app,
                    )
                } else {
                    val cmd = cid?.let { id -> triggerMap.values.find { it.id == id } }
                    Suggestion(
                        text = entry.query,
                        displayText = entry.query,
                        commandTrigger = cmd?.triggers?.firstOrNull(),
                        commandName = cmd?.name,
                        commandIconUrl = cmd?.let { resolveIconUrl(it, DeviceType.Android) },
                        isHistory = true,
                    )
                }
            }
    }

    fun onSearch(searchQuery: String) {
        val cfg = config ?: return
        _suggestions.value = emptyList()

        // ── Local search intercept ────────────────────────────────────────────
        // Must run BEFORE CommandParser so "s <query>" never reaches typo-detection.
        // configHasSTrigger is checked here (independent of localSearchEnabled) so
        // the guard is correct even when the pref was set before a config collision.
        val intercept = shouldInterceptLocalSearch(
            input = searchQuery,
            enabled = themePrefs.localSearchEnabled,
            configHasS = configHasSTrigger(cfg),
        )
        if (intercept.intercept) {
            handleLocalSearch(intercept.query)
            return
        }

        val input = ParseInput(
            rawQuery = searchQuery,
            device = DeviceType.Android,
            config = effectiveConfig(cfg),
            ignoreList = emptyList(),
        )

        when (val result = CommandParser.parseCommand(input)) {
            is ParseOutput.RedirectResult -> {
                searchHistory.addEntry(searchQuery, result.commandId)
                updateChipCommands()
                _searchState.value = SearchState.Navigate(result.url)
            }
            is ParseOutput.TypoResult -> {
                _searchState.value = SearchState.TypoSuggestion(result)
            }
        }
    }

    /**
     * Ctrl+Enter (hardware keyboard only): "I'm feeling lucky"-style navigation
     * via the top-level defaultLuckyUrl template. Falls back to a normal search when
     * the config doesn't define one, the default command doesn't resolve, or the
     * built URL fails the scheme guard. A Google &btnI URL is resolved to its
     * target first so the browser skips Google's "Redirect Notice" interstitial.
     * Mirrors handleLuckySearch in newtab.ts.
     */
    fun onLuckySearch(searchQuery: String) {
        val cfg = config ?: return
        if (searchQuery.isBlank()) return
        if (luckyJob?.isActive == true) return

        val lucky = Lucky.buildLuckyUrl(effectiveConfig(cfg), searchQuery)
        // Tighter than the general allowlist: the defaultLuckyUrl contract is
        // https?:// everywhere it's validated (schema/validator/linter). A refused
        // scheme falls back to a normal search rather than silently eating the keypress.
        if (lucky == null || !LUCKY_URL_SCHEME_RE.containsMatchIn(lucky.url)) {
            onSearch(searchQuery)
            return
        }

        _suggestions.value = emptyList()
        searchHistory.addEntry(searchQuery, lucky.commandId)
        updateChipCommands()
        luckyJob = viewModelScope.launch {
            val url = withContext(io) { resolveLuckyUrl(lucky.url) }
            _searchState.value = SearchState.Navigate(url)
        }
    }

    /**
     * Runs a local-file search for [query] and emits [SearchState.LocalSearchResults].
     *
     * When [page] is 0 the results list resets (new search / filter change).
     * When [page] > 0 the new results are appended to the existing list (load-more).
     *
     * Permission is checked independently here — [themePrefs.localSearchEnabled] is
     * necessary but not sufficient (the pref is not cleared on permission revocation).
     */
    private fun handleLocalSearch(query: String, page: Int = 0) {
        lastLocalSearchQuery = query

        // Blank query (bare "s") — show the results screen without running a search.
        if (query.isBlank()) {
            _searchState.value = SearchState.LocalSearchResults(
                query = query,
                isLoading = false,
            )
            return
        }

        // Independent permission check — do NOT attempt the search without it.
        if (!hasLocalSearchPermission(getApplication())) {
            _searchState.value = SearchState.LocalSearchResults(
                query = query,
                isLoading = false,
                needsPermission = true,
            )
            return
        }

        // Capture existing results before the coroutine (for append in load-more).
        val existingResults = if (page > 0) {
            (_searchState.value as? SearchState.LocalSearchResults)?.results ?: emptyList()
        } else {
            emptyList()
        }

        if (page == 0) {
            _searchState.value = SearchState.LocalSearchResults(query = query, isLoading = true)
        } else {
            _searchState.value = (_searchState.value as? SearchState.LocalSearchResults)
                ?.copy(isLoadingMore = true)
                ?: SearchState.LocalSearchResults(query = query, isLoading = true)
        }

        localSearchJob?.cancel()
        localSearchJob = viewModelScope.launch {
            try {
                val types = themePrefs.localSearchFilterTypes.mapNotNull { s ->
                    runCatching { FileType.fromString(s) }.getOrNull()
                }
                val modifiedRange: DateRange? = datePresetToRange(
                    themePrefs.localSearchFilterDatePreset,
                    System.currentTimeMillis(),
                )
                val req = buildLocalSearchRequest(
                    query = query,
                    queryMode = themePrefs.localSearchQueryMode,
                    sortField = themePrefs.localSearchSortField,
                    sortDir = themePrefs.localSearchSortDir,
                    history = themePrefs.recentlyOpened,
                    types = types,
                    modifiedRange = modifiedRange,
                    pathPrefix = themePrefs.localSearchFilterPathPrefix,
                    titleOnly = themePrefs.localSearchFilterTitleOnly,
                    page = page,
                    caseSensitive = themePrefs.localSearchCaseSensitive,
                    exactPhrase = themePrefs.localSearchExactPhrase,
                )
                val result = withContext(Dispatchers.IO) {
                    MediaStoreSearcher(getApplication<Application>().contentResolver).search(req)
                }
                _searchState.value = SearchState.LocalSearchResults(
                    query = query,
                    results = existingResults + result.results,
                    total = result.total,
                    isLoading = false,
                    isLoadingMore = false,
                    currentPage = page,
                    degraded = result.degraded,
                )
            } catch (e: Exception) {
                val prev = _searchState.value as? SearchState.LocalSearchResults
                _searchState.value = if (prev != null) {
                    prev.copy(isLoading = false, isLoadingMore = false, error = e.message ?: "Search failed")
                } else {
                    SearchState.LocalSearchResults(
                        query = query,
                        isLoading = false,
                        error = e.message ?: "Search failed",
                    )
                }
            }
        }
    }

    /** Dismiss the local-search results screen and return to [SearchState.Idle]. */
    fun dismissLocalSearch() {
        localSearchJob?.cancel()
        if (_searchState.value is SearchState.LocalSearchResults) {
            _searchState.value = SearchState.Idle
        }
    }

    /** Re-run the last local search (e.g. after a permission grant). */
    fun retryLocalSearch() {
        handleLocalSearch(lastLocalSearchQuery)
    }

    /**
     * Fetches the next page of results for the current query and appends them.
     * No-op when already loading or when all results are loaded.
     */
    fun loadMoreLocalSearch() {
        val state = _searchState.value as? SearchState.LocalSearchResults ?: return
        if (state.isLoading || state.isLoadingMore) return
        if (!hasMore(state.results.size, state.total)) return
        handleLocalSearch(lastLocalSearchQuery, page = nextPage(state.currentPage))
    }

    // ── Toolbar control functions ────────────────────────────────────────────

    /** Changes query mode, persists the pref, and re-runs the search from page 0. */
    fun setLocalSearchQueryMode(mode: String) {
        themePrefs.localSearchQueryMode = mode
        _localSearchToolbarState.value = _localSearchToolbarState.value.copy(queryMode = mode)
        handleLocalSearch(lastLocalSearchQuery, page = 0)
    }

    /** Changes sort field, persists the pref, and re-runs the search from page 0. */
    fun setLocalSearchSortField(field: String) {
        themePrefs.localSearchSortField = field
        _localSearchToolbarState.value = _localSearchToolbarState.value.copy(sortField = field)
        handleLocalSearch(lastLocalSearchQuery, page = 0)
    }

    /** Toggles sort direction (asc ↔ desc), persists the pref, and re-runs the search from page 0. */
    fun toggleLocalSearchSortDir() {
        val next = if (themePrefs.localSearchSortDir == "asc") "" else "asc"
        themePrefs.localSearchSortDir = next
        _localSearchToolbarState.value = _localSearchToolbarState.value.copy(sortDir = next)
        handleLocalSearch(lastLocalSearchQuery, page = 0)
    }

    /**
     * Changes the view layout (list/grid), persists the pref.
     * Does NOT re-run the search — re-renders current results in the new layout only.
     */
    fun setLocalSearchView(view: String) {
        themePrefs.localSearchView = view
        _localSearchToolbarState.value = _localSearchToolbarState.value.copy(view = view)
    }

    /** Toggles a file-type filter string, persists, and re-runs the search from page 0. */
    fun toggleLocalSearchFilterType(type: String) {
        val new = toggleType(themePrefs.localSearchFilterTypes, type)
        themePrefs.localSearchFilterTypes = new
        _localSearchToolbarState.value = _localSearchToolbarState.value.copy(filterTypes = new)
        handleLocalSearch(lastLocalSearchQuery, page = 0)
    }

    /** Sets the date-modified preset filter, persists, and re-runs the search from page 0. */
    fun setLocalSearchFilterDatePreset(preset: String) {
        themePrefs.localSearchFilterDatePreset = preset
        _localSearchToolbarState.value = _localSearchToolbarState.value.copy(filterDatePreset = preset)
        handleLocalSearch(lastLocalSearchQuery, page = 0)
    }

    /** Sets the path-prefix filter, persists, and re-runs the search from page 0. */
    fun setLocalSearchFilterPathPrefix(prefix: String) {
        themePrefs.localSearchFilterPathPrefix = prefix
        _localSearchToolbarState.value = _localSearchToolbarState.value.copy(filterPathPrefix = prefix)
        handleLocalSearch(lastLocalSearchQuery, page = 0)
    }

    /** Toggles the title-only filter, persists, and re-runs the search from page 0. */
    fun setLocalSearchFilterTitleOnly(titleOnly: Boolean) {
        themePrefs.localSearchFilterTitleOnly = titleOnly
        _localSearchToolbarState.value = _localSearchToolbarState.value.copy(filterTitleOnly = titleOnly)
        handleLocalSearch(lastLocalSearchQuery, page = 0)
    }

    /** Clears all filter prefs, resets toolbar filter state, and re-runs the search from page 0. */
    fun clearLocalSearchFilters() {
        themePrefs.localSearchFilterTypes = emptyList()
        themePrefs.localSearchFilterDatePreset = "any"
        themePrefs.localSearchFilterPathPrefix = ""
        themePrefs.localSearchFilterTitleOnly = false
        themePrefs.localSearchCaseSensitive = false
        themePrefs.localSearchExactPhrase = false
        _localSearchToolbarState.value = _localSearchToolbarState.value.copy(
            filterTypes = emptyList(),
            filterDatePreset = "any",
            filterPathPrefix = "",
            filterTitleOnly = false,
            caseSensitive = false,
            exactPhrase = false,
        )
        handleLocalSearch(lastLocalSearchQuery, page = 0)
    }

    /** Toggles case-sensitive matching, persists the pref, and re-runs the search from page 0. */
    fun setLocalSearchCaseSensitive(value: Boolean) {
        themePrefs.localSearchCaseSensitive = value
        _localSearchToolbarState.value = _localSearchToolbarState.value.copy(caseSensitive = value)
        handleLocalSearch(lastLocalSearchQuery, page = 0)
    }

    /**
     * Toggles exact-phrase matching, persists the pref, and re-runs the search from page 0.
     * Has no effect in regex mode (the pipeline ignores exactPhrase for regex queries).
     */
    fun setLocalSearchExactPhrase(value: Boolean) {
        themePrefs.localSearchExactPhrase = value
        _localSearchToolbarState.value = _localSearchToolbarState.value.copy(exactPhrase = value)
        handleLocalSearch(lastLocalSearchQuery, page = 0)
    }

    /**
     * Records a file open so it scores higher on subsequent local searches.
     * Called from the UI after a successful [Intent.ACTION_VIEW] launch.
     */
    fun recordFileOpen(fileId: String) {
        themePrefs.addRecentlyOpened(fileId)
    }

    fun acceptTypo() {
        val state = _searchState.value
        if (state is SearchState.TypoSuggestion) {
            val trigger = state.typo.originalQuery.split(Regex("\\s+"))[0]
            // Negative dismissal signal — user confirms the typo was right.
            // Wind the candidate counter back by one (auto-removes if it hits 0).
            autoIgnoreStore.decrement(trigger)

            searchHistory.addEntry(
                state.typo.originalQuery,
                state.typo.suggestedCommand.id,
            )
            updateChipCommands()
            _searchState.value = SearchState.Navigate(state.typo.correctedUrl)
        }
    }

    fun ignoreTypo() {
        val state = _searchState.value
        if (state is SearchState.TypoSuggestion) {
            val trigger = state.typo.originalQuery.split(Regex("\\s+"))[0]

            // Add to the DEVICE-LOCAL ignore list — deliberately NOT the config, so
            // a permanent ignore never dirties the config or pauses remote
            // auto-refresh. It's merged back in by effectiveConfig/effectiveIgnoreList
            // at parse time. Drop any auto-ignore candidate so the manual add wins.
            localIgnoreStore.add(trigger)
            autoIgnoreStore.remove(trigger)

            // Execute the search as if the trigger were ignored (one-shot override).
            val cfg = config ?: return
            val input = ParseInput(
                rawQuery = state.typo.originalQuery,
                device = DeviceType.Android,
                config = effectiveConfig(cfg),
                ignoreList = listOf(trigger),
            )
            val result = CommandParser.parseCommand(input)
            if (result is ParseOutput.RedirectResult) {
                searchHistory.addEntry(state.typo.originalQuery, result.commandId)
                updateChipCommands()
                _searchState.value = SearchState.Navigate(result.url)
            }
        }
    }

    fun fallbackSearchAfterTypo() {
        val state = _searchState.value
        if (state is SearchState.TypoSuggestion) {
            val trigger = state.typo.originalQuery.split(Regex("\\s+"))[0]
            // Positive dismissal signal — bump the counter. Auto-add is handled
            // at parse time by effectiveIgnoreList (Task 6 wires it up).
            autoIgnoreStore.increment(trigger)

            // Force the typo'd trigger into the ignore list for this parse so the
            // query is searched verbatim on the user's default engine — never a
            // hard-coded one.
            val cfg = config ?: return
            val input = ParseInput(
                rawQuery = state.typo.originalQuery,
                device = DeviceType.Android,
                config = effectiveConfig(cfg),
                ignoreList = listOf(trigger),
            )
            val result = CommandParser.parseCommand(input)
            if (result is ParseOutput.RedirectResult) {
                searchHistory.addEntry(state.typo.originalQuery, null)
                _searchState.value = SearchState.Navigate(result.url)
            }
        }
    }


    fun onNavigationHandled() {
        _searchState.value = SearchState.Idle
    }

    /** Dismiss the typo suggestion card without taking any of its three actions.
     *  Invoked when the user presses the system back button while the card is showing. */
    fun dismissTypo() {
        if (_searchState.value is SearchState.TypoSuggestion) {
            _searchState.value = SearchState.Idle
        }
    }

    fun clearHistory() {
        searchHistory.clearHistory()
        if (_query.value.isBlank()) {
            _suggestions.value = emptyList()
        }
    }

    /**
     * R7.1 — remove a single history entry. If the bar is empty, refresh the
     * suggestions flow with the updated recent list.
     */
    fun removeHistoryEntry(query: String) {
        searchHistory.remove(query)
        if (_query.value.isBlank()) refreshRecent()
    }
}
