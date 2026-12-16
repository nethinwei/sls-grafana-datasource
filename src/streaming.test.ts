import {
  type DataFrameJSON,
  type DataQueryRequest,
  type DataSourceInstanceSettings,
  FieldType,
  LiveChannelConnectionState,
  LiveChannelEventType,
  LoadingState,
} from '@grafana/data';
import type { TemplateSrv } from '@grafana/runtime';
import { lastValueFrom, of, toArray } from 'rxjs';

import { SLSDataSource } from './datasource';
import { tailPath, tailQuery } from './streaming';
import type { SLSDataSourceOptions, SLSQuery } from './types';

const getStream = jest.fn();
jest.mock('@grafana/runtime', () => ({
  ...jest.requireActual('@grafana/runtime'),
  getGrafanaLiveSrv: () => ({ getStream }),
  getTemplateSrv: () => ({ getVariables: () => [], replace: (s: string) => s }),
}));

const schema = (n: number): DataFrameJSON => ({
  schema: {
    fields: [
      { name: 'time', type: FieldType.time },
      { name: 'message', type: FieldType.string },
    ],
  },
  data: {
    values: [Array.from({ length: n }, (_, i) => 1700000000000 + i), Array.from({ length: n }, (_, i) => `line ${i}`)],
  },
});

describe('tailPath', () => {
  it('is a valid Grafana Live path, stable per query and distinct across queries', () => {
    const p = tailPath('ls', 'service: api');
    expect(p).toMatch(/^tail\/[0-9a-f]{16}$/);
    expect(tailPath('ls', 'service: api')).toBe(p);
    expect(tailPath('ls', 'service: web')).not.toBe(p);
    expect(tailPath('other', 'service: api')).not.toBe(p);
  });
});

describe('tailQuery', () => {
  beforeEach(() => getStream.mockReset());

  it('subscribes with the query and appends pushed logs', async () => {
    getStream.mockReturnValue(
      of(
        { type: LiveChannelEventType.Message, message: schema(2) },
        { type: LiveChannelEventType.Message, message: { data: { values: [[1700000000005], ['line 5']] } } }
      )
    );
    const out = await lastValueFrom(
      tailQuery('uid1', { refId: 'A', query: ' level: ERROR ', logstore: 'ls' }).pipe(toArray())
    );
    expect(getStream).toHaveBeenCalledWith(
      expect.objectContaining({
        stream: 'uid1',
        path: tailPath('ls', 'level: ERROR'),
        data: { query: 'level: ERROR', logstore: 'ls' },
      })
    );
    const last = out[out.length - 1];
    expect(last.state).toBe(LoadingState.Streaming);
    expect(last.data[0].length).toBe(3);
    expect(last.data[0].refId).toBe('A');
  });

  it('reports channel errors', async () => {
    getStream.mockReturnValue(
      of({
        type: LiveChannelEventType.Status,
        id: 'x',
        timestamp: 0,
        state: LiveChannelConnectionState.Connected,
        error: { message: 'denied' },
      })
    );
    const out = await lastValueFrom(tailQuery('uid1', { refId: 'A', query: '*' }));
    expect(out.state).toBe(LoadingState.Error);
    expect(out.errors?.[0].message).toBe('denied');
  });
});

describe('live tail setting', () => {
  const base = {
    id: 1,
    uid: 'sls',
    type: 'nethinwei-sls-datasource',
    name: 'SLS',
    jsonData: { project: 'p', logstore: 'ls' },
    meta: { streaming: true } as never,
    readOnly: false,
    access: 'proxy',
  } as unknown as DataSourceInstanceSettings<SLSDataSourceOptions>;
  const passthrough = { getVariables: () => [], replace: (s?: string) => s ?? '' } as unknown as TemplateSrv;

  it('hides the Live button when off', () => {
    expect(new SLSDataSource(base, passthrough).meta.streaming).toBe(false);
    expect(
      new SLSDataSource({ ...base, jsonData: { ...base.jsonData, liveTail: true } }, passthrough).meta.streaming
    ).toBe(true);
  });

  it('tails live queries through Grafana Live', async () => {
    getStream.mockReset();
    getStream.mockReturnValue(of({ type: LiveChannelEventType.Message, message: schema(1) }));
    const ds = new SLSDataSource({ ...base, jsonData: { ...base.jsonData, liveTail: true } }, passthrough);
    const request = {
      liveStreaming: true,
      targets: [
        { refId: 'A', query: 'level: ERROR' },
        { refId: 'B', query: 'x', hide: true },
      ],
      scopedVars: {},
    } as unknown as DataQueryRequest<SLSQuery>;
    const out = await lastValueFrom(ds.query(request));
    expect(getStream).toHaveBeenCalledTimes(1);
    expect(out.data[0].refId).toBe('A');
  });

  it('learns how to filter fields seen only in live results', async () => {
    const live = schema(1);
    const expr = `coalesce("detail_code", json_extract_scalar("detail", '$["code"]'))`;
    live.schema!.meta = {
      custom: { logstore: 'ls', filterFields: { detail_code: { expr, search: false } } },
    };
    getStream.mockReset();
    getStream.mockReturnValue(of({ type: LiveChannelEventType.Message, message: live }));
    const ds = new SLSDataSource({ ...base, jsonData: { ...base.jsonData, liveTail: true } }, passthrough);
    const request = {
      liveStreaming: true,
      targets: [{ refId: 'A', query: '*' }],
      scopedVars: {},
    } as unknown as DataQueryRequest<SLSQuery>;
    await lastValueFrom(ds.query(request));
    // Without the description, the field would be taken for an indexed SLS field (a search).
    expect(
      ds.toggleQueryFilter(
        { refId: 'A', query: '*' },
        { type: 'FILTER_FOR', options: { key: 'detail_code', value: 'E1' } }
      ).query
    ).toBe(`* | where ${expr} = 'E1'`);
  });
});
