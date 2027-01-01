import 'package:duanju_app/core_bridge.dart';
import 'package:duanju_app/local_store.dart';
import 'package:duanju_app/models.dart';
import 'package:duanju_app/vertical_feed_screen.dart';
import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:media_kit/media_kit.dart';
import 'package:shared_preferences/shared_preferences.dart';

import 'fixtures.dart';
import 'player_fixtures.dart';

const _a = Drama(id: 'huangdou:1', source: 'huangdou', title: '甲剧', episodes: 3);
const _b = Drama(id: 'huangdou:2', source: 'huangdou', title: '乙剧', episodes: 3);
const _c = Drama(id: 'huangdou:3', source: 'huangdou', title: '丙剧', episodes: 3);

/// 可控的预载/解析仓库：用来验证「预载失败重试 → 切集复用预载 / 未就绪提示」。
class _AutoRepo extends FixtureRepository {
  final preloads = <String>[];
  final resolves = <String>[];
  int failPreloads = 0;
  bool alwaysFailPreload = false;

  @override
  Future<CatalogPage> recommendations(
    String genre, {
    bool more = false,
    bool force = false,
  }) async => CatalogPage(const [_a, _b, _c]);

  @override
  Future<CatalogPage> feedCatalog(
    String source, {
    int page = 1,
    bool force = false,
  }) async => CatalogPage(const [_a, _b, _c]);

  @override
  Future<DramaDetail> detail(Drama drama) async => DramaDetail(drama, [
    Episode({'id': '1', 'title': '第1集', 'currentEpisode': 1}, 1),
    Episode({'id': '2', 'title': '第2集', 'currentEpisode': 2}, 2),
    Episode({'id': '3', 'title': '第3集', 'currentEpisode': 3}, 3),
  ]);

  @override
  Future<PlaybackPlan> resolve(
    Drama drama,
    Episode episode, {
    int quality = 0,
  }) async {
    final key = '${drama.title}${episode.number}';
    resolves.add(key);
    return PlaybackPlan(
      url: 'https://example.test/r-$key-${resolves.length}.mp4',
      session: 'R-$key-${resolves.length}',
    );
  }

  @override
  Future<PlaybackPlan?> preload(
    Drama drama,
    Episode episode, {
    int quality = 0,
    bool online = false,
  }) async {
    final key = '${drama.title}${episode.number}';
    preloads.add(key);
    if (alwaysFailPreload || failPreloads > 0) {
      if (failPreloads > 0) failPreloads--;
      throw AppFailure('合成预载失败');
    }
    return PlaybackPlan(
      url: 'https://example.test/p-$key-${preloads.length}.mp4',
      session: 'P-$key-${preloads.length}',
    );
  }

  @override
  Future<void> release(String session) async {}
}

Future<void> _pump(WidgetTester tester, int frames) async {
  for (var i = 0; i < frames; i++) {
    await tester.pump(const Duration(milliseconds: 20));
  }
}

void _usePhoneSize(WidgetTester tester) {
  tester.view.devicePixelRatio = 1;
  tester.view.physicalSize = const Size(420, 880);
  addTearDown(tester.view.resetDevicePixelRatio);
  addTearDown(tester.view.resetPhysicalSize);
}

Future<List<ScriptedPlayer>> _mountSingle(
  WidgetTester tester,
  _AutoRepo repo,
  LocalStore store,
) async {
  final platforms = <ScriptedPlayer>[];
  await tester.pumpWidget(
    MaterialApp(
      theme: ThemeData.dark(),
      home: Scaffold(
        body: VerticalFeedScreen(
          key: const ValueKey('feed'),
          repository: repo,
          store: store,
          embedded: true,
          active: true,
          singleDrama: _a,
          playerFactory: () {
            final p = ScriptedPlayer();
            platforms.add(p);
            return Player(platformPlayer: p);
          },
          videoBuilder: (controls) => controls,
        ),
      ),
    ),
  );
  return platforms;
}

Future<List<ScriptedPlayer>> _mountFeed(
  WidgetTester tester,
  _AutoRepo repo,
  LocalStore store,
) async {
  final platforms = <ScriptedPlayer>[];
  await tester.pumpWidget(
    MaterialApp(
      theme: ThemeData.dark(),
      home: Scaffold(
        body: VerticalFeedScreen(
          key: const ValueKey('feed'),
          repository: repo,
          store: store,
          embedded: true,
          active: true,
          playerFactory: () {
            final p = ScriptedPlayer();
            platforms.add(p);
            return Player(platformPlayer: p);
          },
          videoBuilder: (controls) => controls,
        ),
      ),
    ),
  );
  return platforms;
}

Future<LocalStore> _newStore() async {
  SharedPreferences.setMockInitialValues(const {});
  final store = LocalStore(await SharedPreferences.getInstance());
  return store;
}

void main() {

  testWidgets('XQ-0173：预载失败会自动重试；重试成功后切集复用预载（0.5 秒延迟）', (tester) async {
    _usePhoneSize(tester);
    final store = await _newStore();
    addTearDown(store.dispose);
    final repo = _AutoRepo()..failPreloads = 1;
    final platforms = await _mountSingle(tester, repo, store);
    await _pump(tester, 60);
    expect(platforms, isNotEmpty);
    expect(platforms.last.opened.length, 1);

    // 起播满 3 秒 → 开始预载下一集；首次合成预载失败。
    platforms.last.reportPosition(const Duration(seconds: 5));
    await _pump(tester, 10);
    expect(repo.preloads, ['甲剧2']);
    expect(find.text('即将播放下一集…'), findsNothing);

    // 1 秒后自动重试，第二次成功。
    await tester.pump(const Duration(milliseconds: 1100));
    await _pump(tester, 30);
    expect(repo.preloads.length, 2, reason: '预载失败后应在约 1 秒后自动重试');

    final resolvesBefore = repo.resolves.length;
    platforms.last.finishEpisode();
    await tester.pump(const Duration(milliseconds: 300));
    await _pump(tester, 5);
    expect(platforms.last.opened.length, 1, reason: '播完后先等 0.5 秒，不应立即切集');
    expect(find.text('即将播放下一集…'), findsOneWidget);

    await tester.pump(const Duration(milliseconds: 300));
    await _pump(tester, 40);
    expect(platforms.last.opened.length, 2, reason: '延迟 0.5 秒后应切到下一集');
    expect(
      Uri.decodeFull(platforms.last.opened.last.uri),
      contains('p-甲剧2'),
      reason: '切集应复用预载结果',
    );
    expect(repo.resolves.length, resolvesBefore, reason: '切到已预载的下一集不应重新 resolve');
  });

  testWidgets('XQ-0173：预载未就绪 → 0.5 秒后中央「重试」提示；点重试加载下一集', (tester) async {
    _usePhoneSize(tester);
    final store = await _newStore();
    addTearDown(store.dispose);
    final repo = _AutoRepo()..alwaysFailPreload = true;
    final platforms = await _mountSingle(tester, repo, store);
    await _pump(tester, 60);

    platforms.last.reportPosition(const Duration(seconds: 5));
    await _pump(tester, 10);
    expect(repo.preloads, ['甲剧2']);

    platforms.last.finishEpisode();
    await tester.pump(const Duration(milliseconds: 300));
    await _pump(tester, 5);
    expect(find.text('下一集还没加载好'), findsNothing, reason: '延迟期间还不应出提示');
    expect(find.text('即将播放下一集…'), findsOneWidget);

    await tester.pump(const Duration(milliseconds: 300));
    await _pump(tester, 8);
    expect(find.text('下一集还没加载好'), findsOneWidget, reason: '0.5 秒后仍未就绪要给提示');
    expect(find.widgetWithText(OutlinedButton, '重试'), findsOneWidget);
    expect(platforms.last.opened.length, 1, reason: '未就绪不应切走');

    final resolvesBefore = repo.resolves.length;
    await tester.tap(find.widgetWithText(OutlinedButton, '重试'));
    await _pump(tester, 40);
    expect(repo.resolves.length, resolvesBefore + 1, reason: '点重试应重新解析下一集');
    expect(platforms.last.opened.length, 2);
    expect(Uri.decodeFull(platforms.last.opened.last.uri), contains('r-甲剧2'));
    expect(find.text('下一集还没加载好'), findsNothing);
  });

  testWidgets('XQ-0173：连播下一部同样延迟 0.5 秒、复用预载', (tester) async {
    _usePhoneSize(tester);
    final store = await _newStore();
    addTearDown(store.dispose);
    final repo = _AutoRepo();
    final platforms = await _mountFeed(tester, repo, store);
    await _pump(tester, 80);

    String current() {
      for (final t in ['甲剧', '乙剧', '丙剧']) {
        if (find.textContaining(t).evaluate().isNotEmpty) return t;
      }
      return '?';
    }

    final first = current();
    expect(first, isNot('?'));

    for (final p in platforms) {
      p.reportPosition(const Duration(seconds: 90));
    }
    await _pump(tester, 80);
    expect(repo.preloads, isNotEmpty, reason: '推进位置后应预载下一部第 1 集');
    final preloaded = repo.preloads.last;

    final resolvesBefore = repo.resolves.length;
    platforms.last.finishEpisode();
    await tester.pump(const Duration(milliseconds: 300));
    await _pump(tester, 5);
    expect(current(), first, reason: '播完后先等 0.5 秒，不应立即跳下一部');

    await tester.pump(const Duration(milliseconds: 300));
    await _pump(tester, 140);
    final second = current();
    expect(second, isNot(first), reason: '延迟后应跳到下一部');
    expect(find.text('下一部还没加载好'), findsNothing);
    expect(repo.resolves.length, resolvesBefore, reason: '下一部应复用预载，不重新 resolve');
    expect(repo.preloads.last, preloaded);
  });

  testWidgets('XQ-0173：连播下一部预载未就绪 → 中央「重试」提示；点重试才切下一部', (tester) async {
    _usePhoneSize(tester);
    final store = await _newStore();
    addTearDown(store.dispose);
    final repo = _AutoRepo()..alwaysFailPreload = true;
    final platforms = await _mountFeed(tester, repo, store);
    await _pump(tester, 80);

    String current() {
      for (final t in ['甲剧', '乙剧', '丙剧']) {
        if (find.textContaining(t).evaluate().isNotEmpty) return t;
      }
      return '?';
    }

    final first = current();
    for (final p in platforms) {
      p.reportPosition(const Duration(seconds: 90));
    }
    await _pump(tester, 80);
    expect(repo.preloads, isNotEmpty);

    platforms.last.finishEpisode();
    await tester.pump(const Duration(milliseconds: 300));
    await _pump(tester, 5);
    expect(find.text('下一部还没加载好'), findsNothing);

    await tester.pump(const Duration(milliseconds: 300));
    await _pump(tester, 12);
    expect(find.text('下一部还没加载好'), findsOneWidget);
    expect(find.widgetWithText(OutlinedButton, '重试'), findsOneWidget);
    expect(current(), first, reason: '未就绪不应自动跳到下一部');

    await tester.tap(find.widgetWithText(OutlinedButton, '重试'));
    await _pump(tester, 160);
    expect(current(), isNot(first), reason: '点重试后应切到下一部');
  });
}
