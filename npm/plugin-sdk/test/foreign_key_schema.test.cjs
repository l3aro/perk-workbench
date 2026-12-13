'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');
const { createServer, minimalDefinition, serviceStub } = require('./helpers.cjs');

test('foreign key responses preserve optional referenced namespace over JSON-RPC', async () => {
  const oldKey = { id: 'old', columns: ['owner_id'], reference_table: 'customers', reference_columns: ['id'], on_delete: 'CASCADE', on_update: 'RESTRICT' };
  const qualifiedKey = { ...oldKey, id: 'new', reference_schema: 'archive' };
  const { server, client } = createServer(minimalDefinition({
    open: async () => ({
      info: { product: 'KV', version: '1' },
      service: serviceStub({ listForeignKeys: async () => [qualifiedKey, oldKey] }),
    }),
  }));
  try {
    await client.initialize();
    await client.request('perk/v1/open', { target: 'kv:x' });
    const keys = await client.request('perk/v1/list_foreign_keys', { session_id: 1, table: 'shop.orders' });
    assert.deepEqual(keys, [qualifiedKey, oldKey]);
    assert.equal(Object.hasOwn(keys[1], 'reference_schema'), false);
  } finally {
    await server.close();
  }
});
