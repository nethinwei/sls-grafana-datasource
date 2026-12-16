import { Button, IconButton, Input, Stack } from '@grafana/ui';
import React, { useState } from 'react';

interface Props {
  value: string[];
  onChange: (value: string[]) => void;
}

let lineFieldKeySeq = 0;
const nextKey = () => `lf-${lineFieldKeySeq++}`;

/** Ordered list of the fields opening the log line. */
export function LineFieldsEditor({ value, onChange }: Props) {
  const [keys, setKeys] = useState<string[]>(() => value.map(nextKey));
  if (keys.length !== value.length) {
    setKeys(
      value.length > keys.length
        ? [...keys, ...Array.from({ length: value.length - keys.length }, nextKey)]
        : keys.slice(0, value.length)
    );
  }

  const move = (i: number, d: -1 | 1) => {
    const next = [...value];
    [next[i], next[i + d]] = [next[i + d], next[i]];
    setKeys((prev) => {
      const nk = [...prev];
      [nk[i], nk[i + d]] = [nk[i + d], nk[i]];
      return nk;
    });
    onChange(next);
  };
  const remove = (i: number) => {
    setKeys((prev) => prev.filter((_, j) => j !== i));
    onChange(value.filter((_, j) => j !== i));
  };
  const add = () => {
    setKeys((prev) => [...prev, nextKey()]);
    onChange([...value, '']);
  };

  return (
    <Stack direction="column" gap={1}>
      {value.map((field, i) => (
        <Stack key={keys[i] ?? i} direction="row" gap={1} alignItems="center">
          <Input
            width={30}
            aria-label={`Line field ${i + 1}`}
            placeholder="field, e.g. service_name"
            value={field}
            onChange={(e) => onChange(value.map((f, j) => (j === i ? e.currentTarget.value.trim() : f)))}
          />
          <IconButton name="arrow-up" tooltip="Move up" disabled={i === 0} onClick={() => move(i, -1)} />
          <IconButton
            name="arrow-down"
            tooltip="Move down"
            disabled={i === value.length - 1}
            onClick={() => move(i, 1)}
          />
          <IconButton name="trash-alt" tooltip="Remove" onClick={() => remove(i)} />
        </Stack>
      ))}
      <div>
        <Button variant="secondary" size="sm" icon="plus" onClick={add}>
          Add field
        </Button>
      </div>
    </Stack>
  );
}
