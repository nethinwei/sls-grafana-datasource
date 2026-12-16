import { css } from '@emotion/css';
import type { GrafanaTheme2 } from '@grafana/data';
import { Button, Icon, Input, Modal, Stack, Text, Tooltip, useStyles2 } from '@grafana/ui';
import React, { useMemo, useState } from 'react';

import type { Catalog, CatalogField } from '../types';

interface Props {
  catalog?: Catalog;
  loading: boolean;
  onRefresh: () => void;
  onDismiss: () => void;
}

function Flag({
  value,
  yes,
  no,
  styles,
}: {
  value: boolean | undefined;
  yes: string;
  no: string;
  styles: ReturnType<typeof getStyles>;
}) {
  if (value === undefined) {
    return <Text color="secondary">?</Text>;
  }
  return (
    <Tooltip content={value ? yes : no}>
      <Icon
        name={value ? 'check' : 'times'}
        aria-label={value ? yes : no}
        className={value ? styles.flagYes : styles.flagNo}
      />
    </Tooltip>
  );
}

function origin(f: CatalogField): string {
  if (!f.rule) {
    return '';
  }
  if (f.slsName) {
    return `${f.rule} of ${f.slsName}`;
  }
  return f.expr ? `${f.rule} rule` : `${f.rule} rule (Grafana only)`;
}

/**
 * The logstore's fields with what can be done with each: search (field index), SQL (statistics),
 * and where the field comes from when a rule renamed or produced it.
 */
export function FieldBrowser({ catalog, loading, onRefresh, onDismiss }: Props) {
  const styles = useStyles2(getStyles);
  const [filter, setFilter] = useState('');
  const [copied, setCopied] = useState<string>();
  const fields = useMemo(() => {
    const f = filter.toLowerCase();
    return (catalog?.fields ?? []).filter(
      (x) => !f || x.name.toLowerCase().includes(f) || x.slsName?.toLowerCase().includes(f)
    );
  }, [catalog, filter]);

  const copyName = (name: string) => {
    navigator.clipboard?.writeText(name).catch(() => undefined);
    setCopied(name);
    window.setTimeout(() => setCopied((cur) => (cur === name ? undefined : cur)), 1500);
  };

  return (
    <Modal title="Fields" isOpen onDismiss={onDismiss} className={styles.modal}>
      <Stack direction="column" gap={1}>
        <Stack direction="row" gap={1} alignItems="center" wrap="wrap">
          <Input
            width={30}
            prefix={<Icon name="search" />}
            placeholder="Filter fields"
            value={filter}
            onChange={(e) => setFilter(e.currentTarget.value)}
          />
          <Button variant="secondary" size="md" icon="sync" disabled={loading} onClick={onRefresh}>
            {loading ? 'Refreshing…' : 'Refresh'}
          </Button>
          <Text color="secondary">
            {catalog?.message ??
              (catalog?.indexKnown
                ? 'From the logstore index and recent logs.'
                : 'The index could not be read (log:GetIndex); fields come from recent logs.')}
          </Text>
        </Stack>
        <div className={styles.tableWrap}>
          <table className={styles.table}>
            <thead>
              <tr>
                <th>Field</th>
                <th>Type</th>
                <th>Search</th>
                <th>SQL</th>
                <th>From</th>
              </tr>
            </thead>
            <tbody>
              {fields.length === 0 ? (
                <tr>
                  <td colSpan={5} className={styles.empty}>
                    <Text color="secondary">
                      {filter
                        ? `No fields matching "${filter}".`
                        : 'No fields discovered yet. Try refreshing or check logstore permissions.'}
                    </Text>
                  </td>
                </tr>
              ) : (
                fields.map((f) => (
                  <tr key={f.name}>
                    <td>
                      <Tooltip content={copied === f.name ? 'Copied' : 'Click to copy field name'}>
                        <button type="button" className={styles.copyBtn} onClick={() => copyName(f.name)}>
                          <code>{f.name}</code>
                          {copied === f.name && <Icon name="check" size="xs" className={styles.flagYes} />}
                        </button>
                      </Tooltip>
                    </td>
                    <td>{f.type ?? ''}</td>
                    <td>
                      {f.slsName ? (
                        <Flag
                          value={f.indexed}
                          yes="Field index: field: value works"
                          no="No index: use | where"
                          styles={styles}
                        />
                      ) : f.expr ? (
                        <Tooltip content={`Filtered with SPL: | where ${f.expr} = …`}>
                          <Text color="info">SPL</Text>
                        </Tooltip>
                      ) : (
                        <Text color="disabled">-</Text>
                      )}
                    </td>
                    <td>
                      {f.slsName ? (
                        <Flag
                          value={f.stats}
                          yes="SQL statistics enabled"
                          no="No SQL statistics"
                          styles={styles}
                        />
                      ) : (
                        <Text color="disabled">-</Text>
                      )}
                    </td>
                    <td>{origin(f)}</td>
                  </tr>
                ))
              )}
            </tbody>
          </table>
        </div>
      </Stack>
    </Modal>
  );
}

const getStyles = (theme: GrafanaTheme2) => ({
  modal: css({ width: '90vw', maxWidth: 1000 }),
  tableWrap: css({
    maxHeight: '65vh',
    overflowY: 'auto',
  }),
  table: css({
    width: '100%',
    borderCollapse: 'collapse',
    'th, td': {
      padding: theme.spacing(0.75, 1),
      borderBottom: `1px solid ${theme.colors.border.weak}`,
      textAlign: 'left',
    },
    th: {
      position: 'sticky',
      top: 0,
      zIndex: 1,
      background: theme.colors.background.primary,
      color: theme.colors.text.secondary,
      fontWeight: theme.typography.fontWeightMedium,
    },
  }),
  empty: css({
    textAlign: 'center',
    padding: theme.spacing(3, 1),
  }),
  flagYes: css({
    color: theme.colors.success.text,
  }),
  flagNo: css({
    color: theme.colors.text.disabled,
  }),
  copyBtn: css({
    display: 'inline-flex',
    alignItems: 'center',
    gap: theme.spacing(0.5),
    background: 'none',
    border: 'none',
    padding: 0,
    color: 'inherit',
    cursor: 'pointer',
    '&:hover code': {
      textDecoration: 'underline',
    },
  }),
});
