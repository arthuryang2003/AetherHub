import httpx
import pytest
from fastapi.testclient import TestClient

from app import create_app
from upstream import Settings
from workflows import csv_insights, knowledge_digest


def test_csv_computes_exact_metrics_and_reports_dirty_rows():
    csv = 'SKU,销售额,备注\r\n001,2.1,"甲,乙"\r\n002,0.1,\r\n002,0.1,\r\n003,,未售'
    report = csv_insights('小店', csv)
    assert '数据行：4；列数：3；完全重复行：1' in report
    assert '销售额：空白 1；不同非空值 2；合计 2.3；均值 0.7667' in report
    assert 'SKU：空白 0；不同非空值 3\n' in report
    assert '备注：空白 2' in report


@pytest.mark.parametrize('source', ['a,b\n1', 'a,a\nx,y', 'a\n"unterminated', 'a\n', 'a\n' + 'x\n'*501])
def test_rejects_bad_or_oversize_csv(source):
    with pytest.raises(ValueError):
        csv_insights('无效表格', source)


def test_grouped_metric_is_based_on_input_rows():
    report = csv_insights('渠道', '渠道,收入\n直播,10\n内容,2\n直播,3\n内容,\n,5')
    assert '按 渠道 分组' in report
    assert '直播：2 行；收入合计：13' in report
    assert '内容：2 行；收入合计：2' in report


def test_grounded_search_preserves_lines_and_reports_no_match():
    report = knowledge_digest('保修期限 warranty', '配送说明\n\n保修期限两年（Warranty）\n保修方式：门店登记')
    assert '[原文第 3 行] 保修期限两年（Warranty）' in report
    assert '[原文第 4 行]' in report
    assert '配送说明' not in report
    assert '没有找到' in knowledge_digest('refund', '保修期限两年')


def test_offline_http_routes_never_call_outbound_and_reject_bad_data():
    settings = Settings(internal_secret='offline-tests', github_token='fixture-gh-secret')
    api = create_app(settings, httpx.MockTransport(lambda _: pytest.fail('Unexpected network')))
    headers = {'X-Runtime-Secret': 'offline-tests'}
    body = {'app_id': 'knowledge-digest', 'product': 'warranty', 'prompt': '\nWarranty accepted. fixture-gh-secret'}
    with TestClient(api) as client:
        assert client.post('/workflow', json=body).status_code == 401
        response = client.post('/workflow', headers=headers, json=body)
        assert response.status_code == 200
        assert response.json()['source'] == 'offline'
        assert '第 2 行' in response.json()['text'] and 'fixture-gh-secret' not in response.text
        response = client.post('/workflow', headers=headers, json={**body, 'app_id': 'csv-insights', 'prompt': 'column'})
        assert response.status_code == 422
        response = client.post('/recommend', headers=headers, json={'query':'帮我检查 CSV 空白和重复行'})
        assert response.json()['app_id'] == 'csv-insights'
