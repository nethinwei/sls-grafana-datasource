import { useState } from 'react';

let keySeq = 0;
const nextKey = () => `row-${keySeq++}`;

/**
 * React keys for the rows of a list edited in place, so that inputs keep their state when rows move
 * or go: one key per row, kept in step with the list's length. Call swap / removeAt / append along
 * with the matching change of the list.
 */
export function useStableKeys(length: number) {
  const [keys, setKeys] = useState<string[]>(() => Array.from({ length }, nextKey));
  if (keys.length !== length) {
    setKeys(
      length > keys.length ? [...keys, ...Array.from({ length: length - keys.length }, nextKey)] : keys.slice(0, length)
    );
  }
  return {
    keys,
    swap: (i: number, j: number) =>
      setKeys((prev) => {
        const next = [...prev];
        [next[i], next[j]] = [next[j], next[i]];
        return next;
      }),
    removeAt: (i: number) => setKeys((prev) => prev.filter((_, j) => j !== i)),
    append: (n = 1) => setKeys((prev) => [...prev, ...Array.from({ length: n }, nextKey)]),
  };
}
