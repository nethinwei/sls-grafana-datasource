import type { DataSourceSettings } from '@grafana/data';
import { fireEvent, render, screen } from '@testing-library/react';
import React from 'react';

import { DEFAULT_FIELD_RULES, OTEL_FIELD_RULES, type SLSDataSourceOptions, type SLSSecureJsonData } from '../types';
import { ConfigEditor } from './ConfigEditor';

function options(): DataSourceSettings<SLSDataSourceOptions, SLSSecureJsonData> {
  return {
    url: 'cn-hangzhou.log.aliyuncs.com',
    jsonData: { project: 'p1', logstore: 'ls1' },
    secureJsonFields: { accessKeyId: true, accessKeySecret: true },
  } as unknown as DataSourceSettings<SLSDataSourceOptions, SLSSecureJsonData>;
}

describe('ConfigEditor', () => {
  it('renders every setting', () => {
    render(<ConfigEditor options={options()} onOptionsChange={jest.fn()} />);
    for (const label of ['Endpoint', 'Project', 'Default logstore', 'Region', 'AccessKey ID', 'AccessKey secret']) {
      // Required fields append " *" in a separate element.
      expect(screen.getByText(new RegExp(`^${label}( \\*)?$`))).toBeInTheDocument();
    }
    // Advanced and Logs are collapsed by default when using defaults.
    expect(screen.queryByText(/^SQL time zone/)).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'Advanced' }));
    fireEvent.click(screen.getByRole('button', { name: 'Logs' }));
    for (const label of ['SQL time zone', 'Level field', 'International site']) {
      expect(screen.getByText(new RegExp(`^${label}( \\*)?$`))).toBeInTheDocument();
    }
    expect(screen.getByDisplayValue('cn-hangzhou.log.aliyuncs.com')).toBeInTheDocument();
    expect(screen.getByDisplayValue('p1')).toBeInTheDocument();
    // Configured secrets are not shown, only a reset button.
    expect(screen.getAllByRole('button', { name: 'Reset' })).toHaveLength(2);
  });

  it('updates jsonData and resets secrets', () => {
    const onChange = jest.fn();
    render(<ConfigEditor options={options()} onOptionsChange={onChange} />);

    fireEvent.change(screen.getByDisplayValue('p1'), { target: { value: ' p2 ' } });
    expect(onChange).toHaveBeenLastCalledWith(
      expect.objectContaining({ jsonData: { project: 'p2', logstore: 'ls1' } })
    );

    fireEvent.click(screen.getAllByRole('button', { name: 'Reset' })[0]);
    expect(onChange).toHaveBeenLastCalledWith(
      expect.objectContaining({
        secureJsonFields: { accessKeyId: false, accessKeySecret: true },
        secureJsonData: { accessKeyId: '' },
      })
    );
  });
});

describe('ConfigEditor authentication', () => {
  it('uses an ECS RAM role instead of an AccessKey', () => {
    const onChange = jest.fn();
    const { rerender } = render(<ConfigEditor options={options()} onOptionsChange={onChange} />);
    fireEvent.click(screen.getByLabelText('ECS RAM role'));
    const next = onChange.mock.calls[onChange.mock.calls.length - 1][0];
    expect(next.jsonData).toEqual({ project: 'p1', logstore: 'ls1', authType: 'ecsRamRole' });

    rerender(<ConfigEditor options={next} onOptionsChange={onChange} />);
    expect(screen.queryByText(/^AccessKey ID/)).not.toBeInTheDocument();
    fireEvent.change(screen.getByRole('textbox', { name: /RAM role name/ }), { target: { value: ' role-a ' } });
    expect(onChange).toHaveBeenLastCalledWith(
      expect.objectContaining({
        jsonData: { project: 'p1', logstore: 'ls1', authType: 'ecsRamRole', ramRoleName: 'role-a' },
      })
    );

    fireEvent.click(screen.getByLabelText('AccessKey'));
    expect(onChange.mock.calls[onChange.mock.calls.length - 1][0].jsonData.authType).toBeUndefined();
  });
});

describe('ConfigEditor logs', () => {
  const lastJson = (fn: jest.Mock) => fn.mock.calls[fn.mock.calls.length - 1][0].jsonData as SLSDataSourceOptions;

  it('edits the default rules into an own list and resets them', () => {
    const onChange = jest.fn();
    const { rerender } = render(<ConfigEditor options={options()} onOptionsChange={onChange} />);
    fireEvent.click(screen.getByRole('button', { name: 'Logs' }));
    expect(screen.getByLabelText('nanos 1')).toHaveValue('__time_ns_part__'); // the default time rule

    fireEvent.click(screen.getByRole('button', { name: 'Add OpenTelemetry renames' }));
    const rules = lastJson(onChange).logs?.rules ?? [];
    expect(rules.slice(0, DEFAULT_FIELD_RULES.length)).toEqual(DEFAULT_FIELD_RULES);
    expect(rules.slice(DEFAULT_FIELD_RULES.length)).toEqual(OTEL_FIELD_RULES);

    const opts = options();
    opts.jsonData.logs = { rules };
    rerender(<ConfigEditor options={opts} onOptionsChange={onChange} />);
    const first = DEFAULT_FIELD_RULES.length; // the first OpenTelemetry rename
    fireEvent.change(screen.getByLabelText(`to ${first + 1}`), { target: { value: 'node' } });
    expect(lastJson(onChange).logs?.rules?.[first]).toEqual({
      type: 'rename',
      from: '__tag__:__hostname__',
      to: 'node',
    });

    fireEvent.click(screen.getByRole('button', { name: 'Reset to defaults' }));
    expect(lastJson(onChange).logs).toBeUndefined();
  });

  it('sets the level field and the line', () => {
    const onChange = jest.fn();
    render(<ConfigEditor options={options()} onOptionsChange={onChange} />);
    fireEvent.click(screen.getByRole('button', { name: 'Logs' }));
    fireEvent.change(screen.getByPlaceholderText('level'), { target: { value: 'severity' } });
    expect(lastJson(onChange).logs).toEqual({ levelField: 'severity' });

    fireEvent.click(screen.getByLabelText('Other fields in line'));
    expect(lastJson(onChange).logs).toEqual({ line: { rest: false } });
  });

  it('orders the line fields', () => {
    const onChange = jest.fn();
    const opts = options();
    opts.jsonData.logs = { line: { fields: ['host_name', 'msg'] } };
    render(<ConfigEditor options={opts} onOptionsChange={onChange} />);
    expect(screen.getByLabelText('Line field 1')).toHaveValue('host_name');

    fireEvent.click(screen.getAllByRole('button', { name: 'Move down' })[0]);
    expect(lastJson(onChange).logs).toEqual({ line: { fields: ['msg', 'host_name'] } });

    fireEvent.click(screen.getByRole('button', { name: 'Add field' }));
    expect(lastJson(onChange).logs?.line?.fields).toEqual(['host_name', 'msg', '']);
  });

  it('sets the memory limits', () => {
    const onChange = jest.fn();
    const { rerender } = render(<ConfigEditor options={options()} onOptionsChange={onChange} />);
    fireEvent.click(screen.getByRole('button', { name: 'Advanced' }));
    fireEvent.change(screen.getByPlaceholderText('200'), { target: { value: '50' } });
    expect(lastJson(onChange).limits).toEqual({ maxFlattenedFields: 50 });

    const opts = options();
    opts.jsonData.limits = { maxFlattenedFields: 50 };
    rerender(<ConfigEditor options={opts} onOptionsChange={onChange} />);
    fireEvent.change(screen.getByPlaceholderText('200'), { target: { value: '' } });
    expect(lastJson(onChange).limits).toBeUndefined();
  });

  it('sets the incomplete-result retry and validates the upper bound', () => {
    const onChange = jest.fn();
    const { rerender } = render(<ConfigEditor options={options()} onOptionsChange={onChange} />);
    fireEvent.click(screen.getByRole('button', { name: 'Advanced' }));
    fireEvent.change(screen.getByPlaceholderText('5'), { target: { value: '20' } });
    expect(lastJson(onChange).limits).toEqual({ incompleteRetrySeconds: 20 });

    const invalidOpts = options();
    invalidOpts.jsonData.limits = { incompleteRetrySeconds: 90 };
    rerender(<ConfigEditor options={invalidOpts} onOptionsChange={onChange} />);
    expect(screen.getByText(/Must be at most 60 seconds/)).toBeInTheDocument();
  });

  it('shows inline validation errors for invalid field rules', () => {
    const opts = options();
    opts.jsonData.logs = { rules: [{ type: 'drop', field: '__pack_meta__' }] };
    render(<ConfigEditor options={opts} onOptionsChange={jest.fn()} />);
    expect(screen.getByText(/__pack_meta__ is needed by log context/)).toBeInTheDocument();
  });

  it('shows unknown rule types instead of failing', () => {
    const opts = options();
    opts.jsonData.logs = { rules: [{ type: 'upper' as never }] };
    render(<ConfigEditor options={opts} onOptionsChange={jest.fn()} />);
    expect(screen.getByText(/unknown rule type "upper"/)).toBeInTheDocument();
  });
});
