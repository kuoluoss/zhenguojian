import 'package:duanju_app/models.dart';
import 'package:flutter_test/flutter_test.dart';

void main() {
  test('transcode playback plans lose remote credentials when switching local', () {
    final plan = PlaybackPlan.fromJson({
      'url': 'http://127.0.0.1/session.mp4',
      'headers': {'Referer': 'https://example.test/'},
      'decryptionKey': '00112233445566778899aabbccddeeff',
      'needsTranscode': true,
      'quality': 720,
      'session': 'session-token',
      'routeIndex': 1,
      'routeCount': 2,
    });
    expect(plan.needsTranscode, isTrue);
    final local = localTranscodedPlan(plan, '/tmp/episode.mp4');
    expect(local.url, '/tmp/episode.mp4');
    expect(local.local, isTrue);
    expect(local.needsTranscode, isFalse);
    expect(local.decryptionKey, isEmpty);
    expect(local.headers, isEmpty);
    expect(local.session, 'session-token');
    expect(local.quality, 720);
  });

  test('removed Huangdou stays out of active app source selections', () {
    expect(SourceSite.values.any((site) => site.id == 'huangdou'), isFalse);
    expect(SourceSite.knownValues.any((site) => site.id == 'huangdou'), isTrue);
    expect(SourceSite.activeValues.map((site) => site.id), isNot(contains('huangdou')));
  });
}
