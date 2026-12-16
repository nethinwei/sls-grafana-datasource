import type { CatalogField } from '../types';
import { fieldSuggestion, startsWithToken } from './completion';

describe('fieldSuggestion', () => {
  it('inserts the SLS name of a field the rules renamed', () => {
    const s = fieldSuggestion(
      { name: 'content_caller', slsName: 'content.caller', type: 'text', indexed: true },
      false
    );
    expect(s.label).toBe('content_caller');
    expect(s.insertText).toBe('content.caller');
  });

  it('inserts the shown name of a renamed field in search and its SLS name after the pipe', () => {
    const f: CatalogField = {
      name: 'service',
      slsName: '__tag__:_container_name_',
      type: 'text',
      indexed: true,
      rule: 'rename',
    };
    expect(fieldSuggestion(f, false).insertText).toBe('service');
    expect(fieldSuggestion(f, true).insertText).toBe('"__tag__:_container_name_"');
  });

  it('lists a field derived by a rule after the SLS fields, marked with its rule', () => {
    const s = fieldSuggestion({ name: 'service', rule: 'extract' }, false);
    expect(s.label).toBe('service');
    expect(s.detail).toBe('derived · extract rule');
    expect(s.sortText).toBe('2service');
  });
});

describe('startsWithToken', () => {
  it('matches the start of the name, not letters inside it', () => {
    expect(startsWithToken({ label: 'service' }, 'servi')).toBe(true);
    expect(startsWithToken({ label: 'content_service_name' }, 'servi')).toBe(false);
  });

  it('matches the SLS name of a renamed field, ignoring case', () => {
    const s = { label: 'content_caller', filterText: 'content_caller content.caller' };
    expect(startsWithToken(s, 'Content.c')).toBe(true);
    expect(startsWithToken(s, 'caller')).toBe(false);
  });

  it('keeps everything before anything is typed', () => {
    expect(startsWithToken({ label: '$__timeGroup' }, '')).toBe(true);
  });
});
