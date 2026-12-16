import {
  type AdHocVariableFilter,
  CoreApp,
  CustomVariableSupport,
  type DataFrame,
  type DataQueryRequest,
  type DataQueryResponse,
  type DataSourceGetTagKeysOptions,
  type DataSourceGetTagValuesOptions,
  type DataSourceInstanceSettings,
  type DataSourceWithLogsContextSupport,
  type DataSourceWithQueryModificationSupport,
  type DataSourceWithSupplementaryQueriesSupport,
  type DataSourceWithToggleableQueryFiltersSupport,
  dateTime,
  LoadingState,
  type LogRowContextOptions,
  LogRowContextQueryDirection,
  type LogRowModel,
  type MetricFindValue,
  type QueryFilterOptions,
  type QueryFixAction,
  type ScopedVars,
  SupplementaryQueryType,
  type SupplementaryQueryOptions,
  type TimeRange,
  type ToggleFilterAction,
} from '@grafana/data';
import { DataSourceWithBackend, getTemplateSrv, type TemplateSrv } from '@grafana/runtime';
import { lastValueFrom, merge, type Observable, of, tap } from 'rxjs';

import { VariableQueryEditor } from './components/VariableQueryEditor';
import {
  addStringFilter,
  hasFieldFilter,
  hasWhereFilter,
  splitStatement,
  toggleFieldFilter,
  toggleWhereFilter,
} from './queryModify';
import { tailQuery } from './streaming';
import { interpolateLogstore, interpolateQuery } from './templating';
import {
  type Catalog,
  type FilterDescriptor,
  QUERY_TYPE_LOGS_CONTEXT,
  QUERY_TYPE_LOGS_VOLUME,
  type SLSDataSourceOptions,
  type SLSQuery,
} from './types';

const CONTEXT_WINDOW_MS = 24 * 3600 * 1000; // GetContextLogs reads at most one day around the log
const MAX_LEARNED_FIELDS = 5000;
const CATALOG_TTL_MS = 5 * 60 * 1000; // same as the backend cache

interface CatalogEntry {
  at: number;
  promise: Promise<Catalog>;
  value?: Catalog;
}

/** A search or SPL statement without SQL returns logs; only plain search has a volume histogram. */
function isPlainSearch(query: SLSQuery): boolean {
  return !query.queryType && splitStatement(query.query ?? '').rest === '';
}

/** Default SQL for new panels and alert rules: event count over time. */
export const DEFAULT_SQL =
  '* | select $__timeGroup(__time__) as time, count(*) as count group by time order by time desc limit 10000';

export class SLSDataSource
  extends DataSourceWithBackend<SLSQuery, SLSDataSourceOptions>
  implements
    DataSourceWithLogsContextSupport<SLSQuery>,
    DataSourceWithSupplementaryQueriesSupport<SLSQuery>,
    DataSourceWithToggleableQueryFiltersSupport<SLSQuery>,
    DataSourceWithQueryModificationSupport<SLSQuery>
{
  readonly defaultLogstore: string;
  readonly project: string;
  readonly levelField: string;
  /** Explore's Live button: follows new logs with SLS consumption (see streaming.ts). */
  readonly liveTail: boolean;
  /** SLS reads log context by lines (GetContextLogs), not by a time window. */
  readonly supportsAdjustableWindow = false;
  /** Field catalogs per logstore ('' = default), see getCatalog. */
  private readonly catalogs = new Map<string, CatalogEntry>();
  /**
   * How to filter the fields of recent results, per logstore and field, as the backend described
   * them (frame meta filterFields); null for fields that exist only in Grafana.
   */
  private readonly filterFields = new Map<string, FilterDescriptor | null>();

  constructor(
    settings: DataSourceInstanceSettings<SLSDataSourceOptions>,
    private readonly templateSrv: TemplateSrv = getTemplateSrv()
  ) {
    super(settings);
    this.defaultLogstore = settings.jsonData.logstore ?? '';
    this.project = settings.jsonData.project ?? '';
    this.levelField = settings.jsonData.logs?.levelField || 'level';
    this.liveTail = Boolean(settings.jsonData.liveTail);
    // plugin.json declares streaming for the plugin; Explore shows the Live button per data source
    // from meta.streaming, so a data source without live tail turns it off.
    if (!this.liveTail) {
      this.meta = { ...this.meta, streaming: false };
    }
    this.variables = new SLSVariableSupport(this);
  }

  // ---------- field catalog ----------

  /**
   * Fields of a logstore as the user sees them: index state, SQL statistics, SLS name of renamed
   * fields and the rule behind derived ones. Completion, query hints, the field browser and filters
   * all read it. Cached for a few minutes; refresh after changing the index.
   */
  getCatalog(logstore?: string, refresh = false): Promise<Catalog> {
    const key = this.catalogLogstore(logstore);
    const hit = this.catalogs.get(key);
    if (hit && !refresh && Date.now() - hit.at < CATALOG_TTL_MS) {
      return hit.promise;
    }
    const entry: CatalogEntry = { at: Date.now(), promise: Promise.resolve({ fields: [], indexKnown: false }) };
    entry.promise = this.postResource<Partial<Catalog>>('api/catalog', { logstore: key || undefined, refresh }).then(
      (c) => {
        entry.value = { fields: c.fields ?? [], indexKnown: Boolean(c.indexKnown), message: c.message };
        if (!entry.value.fields.length) {
          this.forget(key, entry); // nothing learned (no permission, no recent logs): ask again next time
        }
        return entry.value;
      },
      (e) => {
        this.forget(key, entry);
        throw e;
      }
    );
    this.catalogs.set(key, entry);
    return entry.promise;
  }

  /** Drops a catalog entry unless a newer request replaced it meanwhile. */
  private forget(key: string, entry: CatalogEntry) {
    if (this.catalogs.get(key) === entry) {
      this.catalogs.delete(key);
    }
  }

  private resolveLogstore(logstore?: string): string {
    const resolved = interpolateLogstore(logstore, {}, this.templateSrv) ?? '';
    return resolved === this.defaultLogstore ? '' : resolved;
  }

  /**
   * The logstore whose field catalog a query uses, as a cache key: '' for the default logstore, also
   * when a variable cannot be resolved here (outside a dashboard).
   */
  catalogLogstore(logstore?: string): string {
    const resolved = this.resolveLogstore(logstore);
    return resolved.startsWith('$') ? '' : resolved;
  }

  query(request: DataQueryRequest<SLSQuery>): Observable<DataQueryResponse> {
    if (request.liveStreaming && this.liveTail) {
      const targets = request.targets
        .filter((q) => !q.hide && !q.queryType)
        .map((q) => this.applyTemplateVariables(q, request.scopedVars, request.filters));
      if (!targets.length) {
        return of({ data: [], state: LoadingState.Done });
      }
      return merge(...targets.map((q) => tailQuery(this.uid, q))).pipe(tap((res) => this.learnResponse(res)));
    }
    return super.query(request).pipe(tap((res) => this.learnResponse(res)));
  }

  private learnResponse(res: DataQueryResponse) {
    res.data?.forEach((frame) => this.learnFields(frame));
  }

  private learnFields(frame: DataFrame) {
    const custom = frame.meta?.custom as
      { logstore?: string; filterFields?: Record<string, FilterDescriptor | null> } | undefined;
    if (!custom?.filterFields) {
      return;
    }
    if (this.filterFields.size > MAX_LEARNED_FIELDS) {
      this.filterFields.clear(); // past the bound the memory starts over, as in the backend
    }
    const logstore = this.resolveLogstore(custom.logstore);
    Object.entries(custom.filterFields).forEach(([name, d]) => this.filterFields.set(`${logstore}\u0000${name}`, d));
  }

  /** Explore starts with a log search; panels and alert rules with an event count over time. */
  getDefaultQuery(app: CoreApp): Partial<SLSQuery> {
    return app === CoreApp.Explore ? { query: '*' } : { query: DEFAULT_SQL };
  }

  filterQuery(query: SLSQuery): boolean {
    return !query.hide;
  }

  /**
   * Template variables. Dashboard ad hoc filters travel with the query: the backend turns them into
   * search conditions or SPL where clauses with the field catalog.
   */
  applyTemplateVariables(query: SLSQuery, scopedVars: ScopedVars, filters?: AdHocVariableFilter[]): SLSQuery {
    const out: SLSQuery = {
      ...query,
      query: interpolateQuery(query.query ?? '', scopedVars, this.templateSrv),
      logstore: interpolateLogstore(query.logstore, scopedVars, this.templateSrv),
    };
    // Always this request's filters: a query carried over (e.g. from a dashboard into Explore) must
    // not keep filters the user cannot see.
    delete out.adhocFilters;
    if (filters?.length && query.queryType !== QUERY_TYPE_LOGS_CONTEXT) {
      out.adhocFilters = filters;
    }
    return out;
  }

  // ---------- Explore: ➕ / ➖ on log fields ----------

  /**
   * How SLS filters a field shown in Grafana: the backend's description from the result
   * (filterFields). Before any result described it, the field is tried as an indexed SLS field;
   * detected_level stands for the level field.
   */
  private filterTarget(key: string, logstore?: string, frame?: DataFrame): FilterDescriptor | undefined {
    if (frame) {
      this.learnFields(frame);
    }
    const known = this.filterFields.get(`${this.resolveLogstore(logstore)}\u0000${key}`);
    if (known !== undefined) {
      return known ?? undefined;
    }
    const name = key === 'detected_level' ? this.levelField : key;
    return { key: name, expr: `"${name.replace(/"/g, '""')}"`, search: true };
  }

  /**
   * Indexed fields get a search condition (`key: "value"`); fields without an index an SPL
   * `| where` clause, since SLS search cannot use them; flattened JSON fields a where clause on
   * json_extract_scalar, like Loki's `| json | key="value"`.
   */
  toggleQueryFilter(query: SLSQuery, filter: ToggleFilterAction): SLSQuery {
    const target = this.filterTarget(filter.options.key, query.logstore, filter.frame);
    if (!target) {
      return query;
    }
    const negate = filter.type === 'FILTER_OUT';
    const text = query.query ?? '*';
    return {
      ...query,
      query:
        target.search && target.key
          ? toggleFieldFilter(text, target.key, filter.options.value, negate)
          : toggleWhereFilter(text, target.expr, filter.options.value, negate),
    };
  }

  queryHasFilter(query: SLSQuery, filter: QueryFilterOptions): boolean {
    const target = this.filterTarget(filter.key, query.logstore);
    if (!target) {
      return false;
    }
    const text = query.query ?? '';
    return (
      (target.key !== undefined && hasFieldFilter(text, target.key, filter.value)) ||
      hasWhereFilter(text, target.expr, filter.value)
    );
  }

  getSupportedQueryModifications(): string[] {
    return ['ADD_FILTER', 'ADD_FILTER_OUT', 'ADD_STRING_FILTER', 'ADD_STRING_FILTER_OUT'];
  }

  modifyQuery(query: SLSQuery, action: QueryFixAction): SLSQuery {
    const value = action.options?.value ?? '';
    switch (action.type) {
      case 'ADD_FILTER':
      case 'ADD_FILTER_OUT':
        return this.toggleQueryFilter(query, {
          type: action.type === 'ADD_FILTER' ? 'FILTER_FOR' : 'FILTER_OUT',
          options: { key: action.options?.key ?? '', value },
          frame: action.frame,
        });
      case 'ADD_STRING_FILTER':
      case 'ADD_STRING_FILTER_OUT':
        return value
          ? { ...query, query: addStringFilter(query.query ?? '*', value, action.type === 'ADD_STRING_FILTER_OUT') }
          : query;
      default:
        return query;
    }
  }

  // ---------- dashboards: ad hoc filters ----------

  /**
   * Logstore of dashboard filters: the one the dashboard's queries use when they agree, otherwise
   * the data source default.
   */
  private filterLogstore(queries?: SLSQuery[]): string | undefined {
    const logstores = new Set((queries ?? []).filter((q) => !q.hide).map((q) => this.resolveLogstore(q.logstore)));
    const [only] = logstores;
    return logstores.size === 1 && only ? only : undefined;
  }

  /** Filterable fields: SLS fields and flattened JSON fields under their Grafana names, without SLS meta fields. */
  async getTagKeys(options?: DataSourceGetTagKeysOptions<SLSQuery>): Promise<MetricFindValue[]> {
    const catalog = await this.getCatalog(this.filterLogstore(options?.queries));
    return catalog.fields.filter((f) => (f.slsName || f.expr) && !f.name.startsWith('__')).map((f) => ({ text: f.name }));
  }

  /** Most frequent values of a field, restricted by the other filters. */
  async getTagValues(options: DataSourceGetTagValuesOptions<SLSQuery>): Promise<MetricFindValue[]> {
    const res = await this.postResource<{ values?: string[] }>('api/fieldValues', {
      logstore: this.filterLogstore(options.queries),
      key: options.key,
      filters: options.filters.filter((f) => f.key !== options.key),
      from: options.timeRange?.from.valueOf(),
      to: options.timeRange?.to.valueOf(),
    });
    return (res.values ?? []).map((v) => ({ text: v }));
  }

  // ---------- log context ----------

  /**
   * Lines before or after a log, read by SLS from the same source (GetContextLogs). Needs
   * __tag__:__pack_id__ and __pack_meta__, which the backend requests for every log query.
   */
  async getLogRowContext(
    row: LogRowModel,
    options?: LogRowContextOptions,
    query?: SLSQuery
  ): Promise<DataQueryResponse> {
    const packId = fieldValue(row, '__tag__:__pack_id__');
    const packMeta = fieldValue(row, '__pack_meta__');
    if (!packId || !packMeta) {
      return { data: [] };
    }
    const direction = options?.direction === LogRowContextQueryDirection.Forward ? 'forward' : 'backward';
    const target: SLSQuery = {
      refId: `log-context-${row.dataFrame.refId ?? 'A'}-${direction}`,
      datasource: { type: this.type, uid: this.uid },
      logstore: query?.logstore,
      queryType: QUERY_TYPE_LOGS_CONTEXT,
      context: { packId, packMeta, direction, limit: options?.limit ?? 50 },
    };
    const from = dateTime(row.timeEpochMs - CONTEXT_WINDOW_MS);
    const to = dateTime(row.timeEpochMs + CONTEXT_WINDOW_MS);
    const request = {
      targets: [target],
      range: { from, to, raw: { from, to } },
      scopedVars: options?.scopedVars ?? {},
      interval: '1s',
      intervalMs: 1000,
      requestId: target.refId,
      timezone: 'browser',
      app: CoreApp.Explore,
      startTime: Date.now(),
    } as DataQueryRequest<SLSQuery>;
    return lastValueFrom(this.query(request));
  }

  // ---------- logs volume ----------

  getSupportedSupplementaryQueryTypes(): SupplementaryQueryType[] {
    return [SupplementaryQueryType.LogsVolume];
  }

  /** Log counts over time by level, computed by SLS over the whole range (not only returned rows). */
  getSupplementaryQuery(options: SupplementaryQueryOptions, query: SLSQuery): SLSQuery | undefined {
    if (options.type !== SupplementaryQueryType.LogsVolume || !isPlainSearch(query)) {
      return undefined;
    }
    return { ...query, refId: `log-volume-${query.refId}`, queryType: QUERY_TYPE_LOGS_VOLUME };
  }

  getSupplementaryRequest(
    type: SupplementaryQueryType,
    request: DataQueryRequest<SLSQuery>,
    options?: SupplementaryQueryOptions
  ): DataQueryRequest<SLSQuery> | undefined {
    if (type !== SupplementaryQueryType.LogsVolume) {
      return undefined;
    }
    const targets = request.targets
      .filter((q) => !q.hide)
      .map((q) => this.getSupplementaryQuery(options ?? { type }, q))
      .filter((q): q is SLSQuery => q !== undefined);
    return targets.length ? { ...request, targets } : undefined;
  }

  getQueryDisplayText(query: SLSQuery): string {
    const logstore = query.logstore || this.defaultLogstore;
    return (logstore ? `${logstore}: ` : '') + (query.query ?? '');
  }

  /** Logstores of the project; least-privilege AccessKeys only get the default logstore back. */
  async getLogstores(): Promise<string[]> {
    const res = await this.postResource<{ data?: string[] | null }>('api/getLogstoreList', {});
    return res.data ?? [];
  }

  /** SLS console URL showing the same query and time range. */
  async getConsoleUrl(query: SLSQuery, range: TimeRange, scopedVars: ScopedVars = {}): Promise<string> {
    const q = this.applyTemplateVariables(query, scopedVars);
    const params = new URLSearchParams({
      encode: 'base64',
      queryString: base64(q.query || '*'),
      queryTimeType: '99',
      startTime: String(range.from.unix()),
      endTime: String(range.to.unix()),
    });
    const res = await this.postResource<{ url?: string; message?: string }>('api/gotoSLS', {
      logstore: q.logstore,
      encoding: params.toString(),
    });
    if (!res.url) {
      throw new Error(res.message || 'cannot build the SLS console URL');
    }
    return res.url;
  }
}

function fieldValue(row: LogRowModel, name: string): string | undefined {
  const field = row.dataFrame.fields.find((f) => f.name === name);
  const value = field?.values[row.rowIndex];
  return typeof value === 'string' && value !== '' ? value : undefined;
}

function base64(s: string): string {
  const bytes = new TextEncoder().encode(s);
  let bin = '';
  bytes.forEach((b) => (bin += String.fromCharCode(b)));
  return btoa(bin);
}

/** A variable query; SQL results stay a table, whose first column (or text / value) gives the options. */
export function toVariableQuery(stored: Partial<SLSQuery> | undefined): SLSQuery {
  const q = stored ?? {};
  return { ...q, refId: q.refId || 'variable', format: 'table' };
}

/**
 * Variables run a normal query through the backend; Grafana turns the first field of the result
 * (or fields named `text` / `value`) into options, e.g.
 * `* | select service_name from log group by service_name limit 500`.
 */
export class SLSVariableSupport extends CustomVariableSupport<SLSDataSource, SLSQuery> {
  editor = VariableQueryEditor;

  constructor(private readonly datasource: SLSDataSource) {
    super();
  }

  query(request: DataQueryRequest<SLSQuery>): Observable<DataQueryResponse> {
    const targets = request.targets.map((t) => toVariableQuery(t));
    return this.datasource.query({ ...request, targets });
  }
}
