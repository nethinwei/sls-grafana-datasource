import {
  type DataFrameJSON,
  type DataQueryResponse,
  isLiveChannelMessageEvent,
  isLiveChannelStatusEvent,
  LiveChannelScope,
  LoadingState,
  StreamingDataFrame,
} from '@grafana/data';
import { getGrafanaLiveSrv } from '@grafana/runtime';
import { map, type Observable } from 'rxjs';

import { DEFAULT_MAX_LINES, type SLSQuery } from './types';

/**
 * Live tail of one query (Explore's Live button): a Grafana Live channel of this data source. The
 * backend reads new logs with SLS consumption and pushes them (pkg/tail.go); the query travels in
 * the subscription data, so the channel path only needs to tell queries apart. Everyone tailing the
 * same logstore and query shares one channel, as with Loki.
 */
export function tailQuery(dsUid: string, query: SLSQuery): Observable<DataQueryResponse> {
  const data = { query: query.query?.trim() || '*', logstore: query.logstore ?? '' };
  let frame: StreamingDataFrame | undefined;
  return getGrafanaLiveSrv()
    .getStream<DataFrameJSON>({
      scope: LiveChannelScope.DataSource,
      stream: dsUid,
      path: tailPath(data.logstore, data.query),
      data,
    })
    .pipe(
      map((evt): DataQueryResponse => {
        if (isLiveChannelMessageEvent(evt)) {
          if (!frame) {
            frame = StreamingDataFrame.fromDataFrameJSON(evt.message, {
              maxLength: query.maxLines || DEFAULT_MAX_LINES,
            });
          } else {
            frame.push(evt.message);
          }
          frame.refId = query.refId;
        }
        const out: DataQueryResponse = { data: frame ? [frame] : [], key: query.refId, state: LoadingState.Streaming };
        if (isLiveChannelStatusEvent(evt) && evt.error) {
          out.state = LoadingState.Error;
          out.errors = [{ refId: query.refId, message: errorMessage(evt.error) }];
        }
        return out;
      })
    );
}

function errorMessage(e: unknown): string {
  if (typeof e === 'string') {
    return e;
  }
  const m = (e as { message?: unknown } | undefined)?.message;
  return typeof m === 'string' ? m : 'Live tail failed';
}

/**
 * Channel path `tail/<hash>`: Grafana Live allows 160 characters of [A-Za-z0-9_\-/.=], too few for a
 * query. Two 32-bit FNV-1a hashes with different offsets make collisions between queries unlikely.
 */
export function tailPath(logstore: string, query: string): string {
  const key = `${logstore}\u0000${query}`;
  return `tail/${fnv1a(key, 0x811c9dc5)}${fnv1a(key, 0x01000193)}`;
}

function fnv1a(s: string, seed: number): string {
  let h = seed >>> 0;
  for (const b of new TextEncoder().encode(s)) {
    h ^= b;
    h = Math.imul(h, 0x01000193) >>> 0;
  }
  return h.toString(16).padStart(8, '0');
}
