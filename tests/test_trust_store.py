"""Verify the Permit client trust store over loopback TLS (PER-17672)."""

from __future__ import annotations

import asyncio
import datetime as dt
import hashlib
import ipaddress
import os
import ssl
from typing import TYPE_CHECKING, NamedTuple

import certifi
import pytest
from cryptography import x509
from cryptography.hazmat.primitives import hashes, serialization
from cryptography.hazmat.primitives.asymmetric import ec
from cryptography.x509.oid import ExtendedKeyUsageOID, NameOID

from permit_mcp import ConfigError
from permit_mcp.permit_api import PermitApi, PermitApiError, _verified_context
from tests.api_record import PDP, note_origin
from tests.support import settings_for

if TYPE_CHECKING:
    from pathlib import Path

COMPROMISED_ROOTS = {"emSign ECC Root CA - G3", "AAA Certificate Services"}


class Pki(NamedTuple):
    ca_file: Path
    ca_dir: Path
    server_context: ssl.SSLContext


@pytest.fixture
def no_cert_env(monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.delenv("SSL_CERT_FILE", raising=False)
    monkeypatch.delenv("SSL_CERT_DIR", raising=False)


@pytest.mark.usefixtures("no_cert_env")
def test_default_roots_match_the_pinned_bundle() -> None:
    # Exactly certifi's roots: neither OpenSSL's default CA file nor (on Windows) the system stores.
    bundle_context = ssl.create_default_context(cafile=certifi.where())
    context = _verified_context()
    roots = set(context.get_ca_certs(binary_form=True))
    assert roots == set(bundle_context.get_ca_certs(binary_form=True))
    names = {
        entry[1]
        for cert in context.get_ca_certs()
        for field in cert.get("subject", ())
        for entry in field
        if isinstance(entry, tuple) and entry[0] == "commonName"
    }
    assert not COMPROMISED_ROOTS & names


def test_ssl_cert_file_wins_as_in_httpx(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    bundle = tmp_path / "one.pem"
    bundle_context = ssl.create_default_context(cafile=certifi.where())
    pem = ssl.DER_cert_to_PEM_cert(bundle_context.get_ca_certs(binary_form=True)[0])
    bundle.write_text(pem)
    monkeypatch.setenv("SSL_CERT_FILE", str(bundle))
    monkeypatch.setenv("SSL_CERT_DIR", str(tmp_path))
    assert len(_verified_context().get_ca_certs()) == 1


def test_ssl_cert_dir_is_used_alone(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    # An empty directory: nothing preloaded, so no default CA file (or certifi) came with it.
    monkeypatch.delenv("SSL_CERT_FILE", raising=False)
    monkeypatch.setenv("SSL_CERT_DIR", str(tmp_path))
    assert _verified_context().get_ca_certs() == []


@pytest.mark.usefixtures("no_cert_env")
def test_building_a_context_does_not_touch_the_environment() -> None:
    _verified_context()
    assert "SSL_CERT_FILE" not in os.environ
    assert "SSL_CERT_DIR" not in os.environ


def test_invalid_ca_file_is_a_configuration_error(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    monkeypatch.setenv("SSL_CERT_FILE", str(tmp_path / "missing.pem"))
    with pytest.raises(ConfigError, match="SSL_CERT_FILE"):
        PermitApi(settings_for("https://127.0.0.1"))


# End to end: TLS handshakes against a local server whose CA is in neither certifi nor the
# platform store. get_ca_certs() can't see a hashed directory (OpenSSL reads it lazily), and
# only a handshake shows which context aiohttp actually uses.

_CA_NAME = x509.Name([x509.NameAttribute(NameOID.COMMON_NAME, "pin-test-ca")])


def _openssl_subject_hash(name: x509.Name) -> str:
    # X509_NAME_hash: SHA-1 of the DER name without its outer SEQUENCE header, first four bytes
    # little-endian. Exact for a short name made of one lowercase UTF8String, like _CA_NAME.
    digest = hashlib.sha1(name.public_bytes()[2:], usedforsecurity=False).digest()
    return f"{int.from_bytes(digest[:4], 'little'):08x}"


def _certificate(
    subject: x509.Name,
    public_key: ec.EllipticCurvePublicKey,
    ca_key: ec.EllipticCurvePrivateKey,
    extensions: list[tuple[x509.ExtensionType, bool]],
) -> x509.Certificate:
    now = dt.datetime.now(dt.UTC)
    builder = (
        x509.CertificateBuilder()
        .subject_name(subject)
        .issuer_name(_CA_NAME)
        .public_key(public_key)
        .serial_number(x509.random_serial_number())
        .not_valid_before(now - dt.timedelta(minutes=5))
        .not_valid_after(now + dt.timedelta(hours=1))
        .add_extension(
            x509.AuthorityKeyIdentifier.from_issuer_public_key(ca_key.public_key()),
            critical=False,
        )
    )
    for extension, critical in extensions:
        builder = builder.add_extension(extension, critical=critical)
    return builder.sign(ca_key, hashes.SHA256())


@pytest.fixture(scope="module")
def pki(tmp_path_factory: pytest.TempPathFactory) -> Pki:
    directory = tmp_path_factory.mktemp("pki")
    ca_key = ec.generate_private_key(ec.SECP256R1())
    ca_usage = x509.KeyUsage(
        digital_signature=False,
        content_commitment=False,
        key_encipherment=False,
        data_encipherment=False,
        key_agreement=False,
        key_cert_sign=True,
        crl_sign=True,
        encipher_only=False,
        decipher_only=False,
    )
    ca = _certificate(
        _CA_NAME,
        ca_key.public_key(),
        ca_key,
        [
            (x509.BasicConstraints(ca=True, path_length=None), True),
            (ca_usage, True),
            (x509.SubjectKeyIdentifier.from_public_key(ca_key.public_key()), False),
        ],
    )
    leaf_key = ec.generate_private_key(ec.SECP256R1())
    leaf = _certificate(
        x509.Name([x509.NameAttribute(NameOID.COMMON_NAME, "localhost")]),
        leaf_key.public_key(),
        ca_key,
        [
            (
                x509.SubjectAlternativeName([x509.IPAddress(ipaddress.ip_address("127.0.0.1"))]),
                False,
            ),
            (x509.BasicConstraints(ca=False, path_length=None), True),
            (x509.ExtendedKeyUsage([ExtendedKeyUsageOID.SERVER_AUTH]), False),
        ],
    )
    pem = serialization.Encoding.PEM
    ca_file = directory / "ca.pem"
    ca_file.write_bytes(ca.public_bytes(pem))
    ca_dir = directory / "hashed"
    ca_dir.mkdir()
    (ca_dir / f"{_openssl_subject_hash(_CA_NAME)}.0").write_bytes(ca.public_bytes(pem))
    leaf_file = directory / "leaf.pem"
    leaf_file.write_bytes(
        leaf.public_bytes(pem)
        + leaf_key.private_bytes(
            pem, serialization.PrivateFormat.PKCS8, serialization.NoEncryption()
        )
    )
    server_context = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
    server_context.load_cert_chain(leaf_file)
    return Pki(ca_file, ca_dir, server_context)


async def _check(pki: Pki) -> bool:
    async def respond(reader: asyncio.StreamReader, writer: asyncio.StreamWriter) -> None:
        headers = await reader.readuntil(b"\r\n\r\n")
        for header in headers.splitlines():
            if header.lower().startswith(b"content-length:"):
                await reader.readexactly(int(header.split(b":")[1]))
        writer.write(
            b'HTTP/1.1 200 OK\r\nContent-Length: 14\r\nConnection: close\r\n\r\n{"allow":true}'
        )
        await writer.drain()
        writer.close()
        await writer.wait_closed()

    server = await asyncio.start_server(respond, "127.0.0.1", 0, ssl=pki.server_context)
    async with server:
        url = f"https://127.0.0.1:{server.sockets[0].getsockname()[1]}"
        note_origin(url, PDP)
        api = PermitApi(settings_for(url, pdp_url=url))
        try:
            return await api.check_permission("alice", action="read", resource_instance=None)
        finally:
            await api.aclose()


@pytest.mark.usefixtures("no_cert_env")
async def test_rejects_a_ca_outside_the_pinned_bundle(pki: Pki) -> None:
    with pytest.raises(PermitApiError, match="ClientConnectorCertificateError"):
        await _check(pki)


@pytest.mark.usefixtures("no_cert_env")
@pytest.mark.parametrize("variable", ["SSL_CERT_FILE", "SSL_CERT_DIR"])
async def test_trusts_the_ca_the_variable_names(
    pki: Pki, variable: str, monkeypatch: pytest.MonkeyPatch
) -> None:
    location = pki.ca_file if variable == "SSL_CERT_FILE" else pki.ca_dir
    monkeypatch.setenv(variable, str(location))
    assert await _check(pki)


async def test_ssl_cert_dir_is_not_loaded_when_ssl_cert_file_is_set(
    pki: Pki, monkeypatch: pytest.MonkeyPatch
) -> None:
    monkeypatch.setenv("SSL_CERT_FILE", certifi.where())
    monkeypatch.setenv("SSL_CERT_DIR", str(pki.ca_dir))
    with pytest.raises(PermitApiError, match="ClientConnectorCertificateError"):
        await _check(pki)
