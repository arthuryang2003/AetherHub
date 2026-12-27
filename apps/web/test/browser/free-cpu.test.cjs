const assert = require('node:assert/strict');
const test = require('node:test');
const {assertFreeWallet, verifyFreeRun} = require('./workflow-regression.cjs');
const {sampleRun} = require('./p4-fixture.cjs');

test('even a reversed hold or fractional charge fails the free CPU wallet check', () => {
  const wallet = {
    unit: 'points', balance_points: 30, available_points: 30, held_points: 0,
    precision: {unit: 'point_minor', scale: 100, balance_minor: 3000, available_minor: 3000, held_minor: 0},
    items: [{type: 'credit', amount_points: 30}], items_minor: [{type: 'credit', amount_minor: 3000}],
  };
  assertFreeWallet(wallet);
  for (const mutation of [
    {balance_points: 27}, {available_points: 27}, {held_points: 3},
    {precision: {...wallet.precision, available_minor: 2999, held_minor: 1}},
    {items: [...wallet.items, {type: 'freeze', amount_points: 3}, {type: 'release', amount_points: 3}]},
    {items_minor: [...wallet.items_minor, {type: 'charge', amount_minor: 1}]},
  ]) assert.throws(() => assertFreeWallet({...wallet, ...mutation}), assert.AssertionError);
});

test('free CPU receipt must match the instance, application, status and zero budget/spend', () => {
  const submission = {instance_id: 'synthetic-instance'};
  const receipt = {...sampleRun, ...submission};
  const verify = changes => verifyFreeRun({...receipt, ...changes}, submission, 'copywriter', 'SUCCEEDED');
  verify({});
  for (const mutation of [
    {app_id: 'csv-insights'}, {instance_id: 'foreign'}, {mode: 'live'}, {status: 'FAILED'},
    {budget_points: 3}, {spent_points: 3}, {spent_points: undefined}, {unit: 'cents'},
  ]) assert.throws(() => verify(mutation), assert.AssertionError);
});
