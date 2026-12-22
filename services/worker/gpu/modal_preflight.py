"""Offline plan/eligibility check only. No Modal import, credential read or provider calls."""
import argparse
import importlib.metadata
import json
from decimal import Decimal

T4_PER_SECOND_USD = Decimal('0.000150')
SANDBOX_CPU_ONE_CORE_USD = 3 * Decimal('0.0000131')
SANDBOX_ONE_GIB_USD = 3 * Decimal('0.00000222')
EXECUTION_SECONDS = 30
PROTECTIVE_RESOURCE_SECONDS = 90
CNY_CEILING = 20


def plan():
    try:
        version = importlib.metadata.version('modal')
    except importlib.metadata.PackageNotFoundError:
        version = None
    return {
        'provider': 'Modal',
        'status': 'blocked',
        'action': 'no_resource_created',
        'local_modal_sdk_version': version,
        'verified_profile': False,
        'provider_exec_timeout_verified': False,
        'provider_all_in_cap_verified': False,
        'candidate_resource': 'one NVIDIA T4 Sandbox with 1 physical CPU core, 1 GiB fixed RAM limit',
        'authorized_max_execution_seconds': EXECUTION_SECONDS,
        'protective_resource_lifetime_seconds': PROTECTIVE_RESOURCE_SECONDS,
        'authorized_max_total_cny': CNY_CEILING,
        'illustrative_90s_resources_usd_not_all_in_max': str(PROTECTIVE_RESOURCE_SECONDS * (T4_PER_SECOND_USD + SANDBOX_CPU_ONE_CORE_USD + SANDBOX_ONE_GIB_USD)),
        'unverified': [
            'operator authentication, target workspace and account-specific billing',
            'provider enforced execution cut-off, bounded startup and cleanup account costs',
            'hard CPU/RAM bounds applying to all billed resource phases',
            'single USD quote and all-in CNY ceiling including plan/taxes/exchange/fees',
            'creation idempotency/no ambiguous redispatch and billable-stop evidence',
        ],
    }


def main():
    cli = argparse.ArgumentParser(description=__doc__)
    cli.add_argument('--json', action='store_true', help='output an offline, machine-readable plan')
    args = cli.parse_args()
    summary = plan()
    if args.json:
        print(json.dumps(summary, ensure_ascii=False, indent=2))
    else:
        print('BLOCKED: no cloud resource created. Modal SDK installed:', summary['local_modal_sdk_version'] is not None)
        for reason in summary['unverified']:
            print('-', reason)
    return 2


if __name__ == '__main__':
    raise SystemExit(main())
