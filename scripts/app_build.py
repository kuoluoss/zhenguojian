import base64
import json
import re
from dataclasses import dataclass
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
VERSIONS_FILE = ROOT / 'versions.json'

EDITIONS = {
    'all': ('真果鉴', 'zhenguojian'),
    'languo': ('蓝果鉴', 'languojian'),
    'hongguo': ('红果鉴', 'hongguojian'),
}
DEFAULT_EDITION = 'all'
_VERSION_PATTERN = re.compile(r'^\d+\.\d+\.\d+$')


def read_version(slug, path=None):
    data = json.loads(Path(path or VERSIONS_FILE).read_text(encoding='utf-8'))
    record = data.get(slug) if isinstance(data, dict) else None
    if not isinstance(record, dict):
        raise ValueError('versions.json 缺少版本记录：' + slug)
    version = str(record.get('version', ''))
    build = record.get('build')
    if not _VERSION_PATTERN.match(version):
        raise ValueError('versions.json 版本号不合法：' + slug)
    if not isinstance(build, int) or isinstance(build, bool) or build < 1:
        raise ValueError('versions.json 构建号不合法：' + slug)
    return version, build


@dataclass(frozen=True)
class BuildVariant:
    edition: str = DEFAULT_EDITION

    def __post_init__(self):
        if self.edition not in EDITIONS:
            raise ValueError('未知构建版本：' + str(self.edition))

    @property
    def all_sources(self):
        return self.edition == 'all'

    @property
    def name(self):
        return EDITIONS[self.edition][0]

    @property
    def slug(self):
        return EDITIONS[self.edition][1]

    @property
    def version_name(self):
        return read_version(self.slug)[0]

    @property
    def build_number(self):
        return read_version(self.slug)[1]

    @property
    def full_version(self):
        return f'{self.version_name}+{self.build_number}'

    @property
    def arguments(self):
        return ['--edition', self.edition]

    @property
    def flutter_arguments(self):
        return [
            '--dart-define=EDITION=' + self.edition,
            '--dart-define=APP_VERSION=' + self.full_version,
        ]

    @property
    def version_arguments(self):
        return ['--build-name', self.version_name, '--build-number', str(self.build_number)]

    @property
    def linker_flags(self):
        return '-s -w -X duanjuapp/native/core.buildEdition=' + self.edition

    @classmethod
    def from_dart_defines(cls, encoded):
        values = {}
        for item in encoded.split(','):
            if not item:
                continue
            key, separator, value = base64.b64decode(item, validate=True).decode('utf-8').partition('=')
            if separator:
                values[key] = value
        edition = values.get('EDITION')
        if edition in EDITIONS:
            return cls(edition)
        # 兼容旧参数：ALL_SOURCES=true 视为全源版本。
        return cls('all' if values.get('ALL_SOURCES') == 'true' else DEFAULT_EDITION)


def add_variant_argument(parser):
    parser.add_argument('--edition', choices=list(EDITIONS), default=DEFAULT_EDITION,
                        help='构建版本：all=真果鉴（全源含蓝果）/ languo=蓝果鉴（仅蓝果）/ hongguo=红果鉴（仅红果）')
