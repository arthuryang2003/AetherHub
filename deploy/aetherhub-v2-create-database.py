"""Create the Core database in the launcher's isolated PostgreSQL instance."""
import ctypes
import os
from pathlib import Path
import re
import sys


def create_database(library, admin_dsn, integration=False, fixture_instance=None, verify=False):
    with os.add_dll_directory(str(library.parent)):
        libpq = ctypes.CDLL(str(library))
    signature = {
        "PQconnectdb": ([ctypes.c_char_p], ctypes.c_void_p),
        "PQstatus": ([ctypes.c_void_p], ctypes.c_int),
        "PQexec": ([ctypes.c_void_p, ctypes.c_char_p], ctypes.c_void_p),
        "PQresultStatus": ([ctypes.c_void_p], ctypes.c_int),
        "PQntuples": ([ctypes.c_void_p], ctypes.c_int),
        "PQgetvalue": ([ctypes.c_void_p, ctypes.c_int, ctypes.c_int], ctypes.c_char_p),
        "PQclear": ([ctypes.c_void_p], None),
        "PQfinish": ([ctypes.c_void_p], None),
    }
    for name, (arguments, result) in signature.items():
        function = getattr(libpq, name)
        function.argtypes, function.restype = arguments, result

    conn = libpq.PQconnectdb(admin_dsn)
    try:
        if not conn or libpq.PQstatus(conn) != 0:
            raise RuntimeError("Cannot authenticate to the isolated PostgreSQL instance.")
        if fixture_instance is not None:
            database = b"aetherhub_v2" if verify else b"postgres"
            result = libpq.PQexec(conn, b"SELECT current_user WHERE current_user = 'aether_model_fixture' "
                                  b"AND current_setting('aetherhub.local_model_fixture', true) = '" + fixture_instance
                                  + b"' AND current_database() = '" + database + b"' "
                                  b"AND inet_server_addr() = '127.0.0.1' AND inet_server_port() = 57632")
            try:
                if not result or libpq.PQresultStatus(result) != 2 or libpq.PQntuples(result) != 1:
                    raise RuntimeError("PostgreSQL did not confirm the isolated model fixture identity.")
                if verify:
                    return libpq.PQgetvalue(result, 0, 0).decode("ascii")
            finally:
                libpq.PQclear(result)
        if integration:
            result = libpq.PQexec(conn, b"SELECT 1 WHERE current_setting('aetherhub.v2_integration', true) = 'on' "
                                        b"AND current_user = 'aether_v2_integration' AND inet_server_port() = 58632")
            try:
                if not result or libpq.PQresultStatus(result) != 2 or libpq.PQntuples(result) != 1:
                    raise RuntimeError("PostgreSQL did not confirm the independent integration profile.")
            finally:
                libpq.PQclear(result)
        database = b"aetherhub_v2_integration" if integration else b"aetherhub_v2"
        result = libpq.PQexec(conn, b"SELECT 1 FROM pg_catalog.pg_database WHERE datname = '" + database + b"'")
        try:
            if not result or libpq.PQresultStatus(result) != 2:  # PGRES_TUPLES_OK
                raise RuntimeError("Cannot inspect the isolated PostgreSQL catalog.")
            if libpq.PQntuples(result):
                return
        finally:
            libpq.PQclear(result)
        result = libpq.PQexec(conn, b"CREATE DATABASE " + database)
        try:
            if not result or libpq.PQresultStatus(result) != 1:  # PGRES_COMMAND_OK
                raise RuntimeError("Cannot create the isolated Core database.")
        finally:
            libpq.PQclear(result)
    finally:
        libpq.PQfinish(conn)


if __name__ == "__main__":
    password = sys.stdin.buffer.read(65)
    profile = sys.argv[2:]
    verify = profile[:1] == ["--verify-model-fixture"]
    fixture = verify or profile[:1] == ["--model-fixture"]
    integration = profile == ["--restricted-integration"]
    instance = None
    if fixture:
        if len(profile) != 2 or not re.fullmatch(r"[0-9a-f]{32}", profile[1]):
            sys.exit("Missing or invalid model fixture instance.")
        instance = profile[1].encode("ascii")
        secret = password.removeprefix(b"fixture_")
        valid = password != secret and len(secret) == 32
        endpoint = b"aether_model_fixture:%s@127.0.0.1:57632"
    else:
        secret = password
        valid = len(secret) == 64 and sys.argv[2:] in ([], ["--offline-check"], ["--restricted-integration"])
        if integration:
            endpoint = b"aether_v2_integration:%s@127.0.0.1:58632"
        else:
            port = b"58432" if sys.argv[2:] else b"56432"
            endpoint = b"aether_v2_parallel:%s@127.0.0.1:" + port
    if not valid or any(byte not in b"0123456789abcdef" for byte in secret):
        sys.exit("Missing or invalid isolated PostgreSQL credential.")
    try:
        database = b"aetherhub_v2" if verify else b"postgres"
        role = create_database(Path(sys.argv[1]), b"postgres://" + endpoint % password
                               + b"/" + database + b"?sslmode=disable&connect_timeout=3", integration, instance, verify)
        if verify:
            print(role)
    except RuntimeError as error:
        sys.exit(str(error))
