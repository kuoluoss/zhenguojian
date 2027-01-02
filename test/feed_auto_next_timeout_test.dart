import 'dart:async';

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

/// 可控的预载/解析仓库：验证「直接切到下一集 → 5 秒未出画才提示重试 → 加载继续」。
class _AutoRepo extends FixtureRepository {
  final preloads = <String>[];
  final resolves = <String>[];
  int failPreloads = 0;
  bool alwaysFailPreload = false;
  bool holdResolve = false;
  String? resolveError;
  final pending = <({String key, Completer<PlaybackPlan> completer})>[];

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
    final error = resolveError;
    if (error != null) throw AppFailure(error);
    if (holdResolve) {
      final completer = Completer<PlaybackPlan>();
      pending.add((key: key, completer: completer));
      return completer.future;
    }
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

/// 补全最近一个挂起的 resolve（模拟「5 秒后加载才完成」）。
void _completeLatest(_AutoRepo repo, String key) {
  final index = repo.pending.lastIndexWhere((e) => e.key == key);
  expect(index, isNot(-1), reason: '应有挂起的 resolve：$key');
  final entry = repo.pending.removeAt(index);
  entry.completer.complete(
    PlaybackPlan(
      url: 'https://example.test/late-$key-${repo.pending.length}.mp4',
      session: 'L-$key-${repo.pending.length}',
    ),
  );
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

String _dramaOf(String text) {
  for (final t in ['甲剧', '乙剧', '丙剧']) {
    if (text.contains(t)) return t;
  }
  return '?';
}

void main() {
  testWidgets('XQ-0176：预载自动重试成功 → 0.5 秒后直接切下一集并复用预载', (tester) async {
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
    expect(find.text('下一集还没加载好'), findsNothing);

    // 已经出画：等过 5 秒也不应出现超时提示。
    await tester.pump(const Duration(milliseconds: 6000));
    await _pump(tester, 10);
    expect(find.text('下一集还没加载好'), findsNothing);
  });

  testWidgets('XQ-0176：预载没就绪 → 直接切下一集现加载，加载成功不出提示', (tester) async {
    _usePhoneSize(tester);
    final store = await _newStore();
    addTearDown(store.dispose);
    final repo = _AutoRepo()..alwaysFailPreload = true;
    final platforms = await _mountSingle(tester, repo, store);
    await _pump(tester, 60);

    platforms.last.reportPosition(const Duration(seconds: 5));
    await _pump(tester, 10);
    expect(repo.preloads, ['甲剧2']);
    final resolvesBefore = repo.resolves.length;

    platforms.last.finishEpisode();
    await tester.pump(const Duration(milliseconds: 300));
    await _pump(tester, 5);
    expect(find.text('即将播放下一集…'), findsOneWidget);
    expect(find.text('下一集还没加载好'), findsNothing);

    // 0.5 秒到点：不再等预载，直接切到第 2 集（预载未命中 → 现 resolve）。
    await tester.pump(const Duration(milliseconds: 300));
    await _pump(tester, 60);
    expect(repo.resolves.length, resolvesBefore + 1, reason: '应现解析第 2 集');
    expect(repo.resolves.last, '甲剧2');
    expect(platforms.last.opened.length, 2);
    expect(Uri.decodeFull(platforms.last.opened.last.uri), contains('r-甲剧2'));
    expect(find.text('下一集还没加载好'), findsNothing);
    expect(find.widgetWithText(OutlinedButton, '重试'), findsNothing);

    // 已加载成功：5 秒窗口过后也不应出提示。
    await tester.pump(const Duration(milliseconds: 6000));
    await _pump(tester, 10);
    expect(find.text('下一集还没加载好'), findsNothing);
  });

  testWidgets('XQ-0176：切到下一集后 5 秒仍未出画 → 出重试提示；加载继续，成功后自动播放并撤掉提示', (
    tester,
  ) async {
    _usePhoneSize(tester);
    final store = await _newStore();
    addTearDown(store.dispose);
    final repo = _AutoRepo()..alwaysFailPreload = true;
    final platforms = await _mountSingle(tester, repo, store);
    await _pump(tester, 60);
    expect(platforms.last.opened.length, 1);
    repo.holdResolve = true;

    platforms.last.reportPosition(const Duration(seconds: 5));
    await _pump(tester, 10);

    platforms.last.finishEpisode();
    await tester.pump(const Duration(milliseconds: 300));
    await _pump(tester, 5);
    expect(find.text('即将播放下一集…'), findsOneWidget);

    await tester.pump(const Duration(milliseconds: 300));
    await _pump(tester, 20);
    expect(platforms.last.opened.length, 1, reason: '新集 resolve 未返回，还没 open');
    expect(find.text('正在加载视频…'), findsOneWidget, reason: '切到新集后应显示加载提示');
    expect(find.text('下一集还没加载好'), findsNothing, reason: '5 秒内不应出重试提示');
    expect(find.widgetWithText(OutlinedButton, '重试'), findsNothing);

    // 约 4.6 秒：仍不应出提示。
    await tester.pump(const Duration(milliseconds: 4200));
    await _pump(tester, 5);
    expect(find.text('下一集还没加载好'), findsNothing);

    // 超过 5 秒：出提示，加载提示让位给提示层。
    await tester.pump(const Duration(milliseconds: 1500));
    await _pump(tester, 5);
    expect(find.text('下一集还没加载好'), findsOneWidget);
    expect(find.widgetWithText(OutlinedButton, '重试'), findsOneWidget);
    expect(find.text('正在加载视频…'), findsNothing);
    expect(platforms.last.opened.length, 1);

    // 提示出现后加载继续：补全挂起的 resolve → 自动播放并撤掉提示（不需点重试）。
    _completeLatest(repo, '甲剧2');
    await _pump(tester, 60);
    expect(platforms.last.opened.length, 2);
    expect(platforms.last.state.playing, isTrue);
    expect(find.text('下一集还没加载好'), findsNothing, reason: '加载成功后提示应自动消失');
    expect(find.widgetWithText(OutlinedButton, '重试'), findsNothing);

    await tester.pump(const Duration(milliseconds: 6000));
    await _pump(tester, 10);
    expect(find.text('下一集还没加载好'), findsNothing);
  });

  testWidgets('XQ-0176：提示上点「重试」→ 重新加载当前这集（再次 resolve）', (tester) async {
    _usePhoneSize(tester);
    final store = await _newStore();
    addTearDown(store.dispose);
    final repo = _AutoRepo()..alwaysFailPreload = true;
    final platforms = await _mountSingle(tester, repo, store);
    await _pump(tester, 60);
    repo.holdResolve = true;

    platforms.last.reportPosition(const Duration(seconds: 5));
    await _pump(tester, 10);
    platforms.last.finishEpisode();
    await tester.pump(const Duration(milliseconds: 300));
    await _pump(tester, 5);
    await tester.pump(const Duration(milliseconds: 300));
    await _pump(tester, 20);
    await tester.pump(const Duration(milliseconds: 5700));
    await _pump(tester, 5);
    expect(find.text('下一集还没加载好'), findsOneWidget);

    final resolvesBefore = repo.resolves.length;
    expect(repo.resolves.last, '甲剧2');
    await tester.tap(find.widgetWithText(OutlinedButton, '重试'));
    await _pump(tester, 20);
    expect(repo.resolves.length, resolvesBefore + 1, reason: '点重试应重新解析当前这集');
    expect(repo.resolves.last, '甲剧2');
    expect(find.text('下一集还没加载好'), findsNothing, reason: '点重试后应回到加载中');
    expect(find.text('正在加载视频…'), findsOneWidget);
    expect(platforms.last.opened.length, 1);

    _completeLatest(repo, '甲剧2');
    await _pump(tester, 60);
    expect(platforms.last.opened.length, 2);
    expect(platforms.last.state.playing, isTrue);
    expect(find.text('下一集还没加载好'), findsNothing);
  });

  testWidgets('XQ-0176：明确报错立即显示错误+重试（不等 5 秒）；点重试重新加载成功', (tester) async {
    _usePhoneSize(tester);
    final store = await _newStore();
    addTearDown(store.dispose);
    final repo = _AutoRepo()..alwaysFailPreload = true;
    final platforms = await _mountSingle(tester, repo, store);
    await _pump(tester, 60);
    expect(platforms.last.opened.length, 1);
    repo.resolveError = '合成解析失败';

    platforms.last.reportPosition(const Duration(seconds: 5));
    await _pump(tester, 10);

    platforms.last.finishEpisode();
    await tester.pump(const Duration(milliseconds: 300));
    await _pump(tester, 5);
    await tester.pump(const Duration(milliseconds: 300));
    await _pump(tester, 60);

    // 明确失败：立即显示错误文案+重试按钮，不等 5 秒；也不显示「还没加载好」。
    expect(find.text('合成解析失败'), findsOneWidget);
    expect(find.widgetWithText(OutlinedButton, '重试'), findsOneWidget);
    expect(find.text('下一集还没加载好'), findsNothing);
    expect(platforms.last.opened.length, 1);

    // 超过 5 秒也不应把错误层换成超时提示。
    await tester.pump(const Duration(milliseconds: 6000));
    await _pump(tester, 10);
    expect(find.text('合成解析失败'), findsOneWidget);
    expect(find.text('下一集还没加载好'), findsNothing);

    repo.resolveError = null;
    await tester.tap(find.widgetWithText(OutlinedButton, '重试'));
    await _pump(tester, 80);
    expect(platforms.last.opened.length, 2);
    expect(platforms.last.state.playing, isTrue);
    expect(find.text('合成解析失败'), findsNothing);
    expect(find.text('下一集还没加载好'), findsNothing);
  });

  testWidgets('XQ-0176：连播下一部 0.5 秒后直接跳转；5 秒未出画在新页提示「下一部还没加载好」；加载完成自动播放', (
    tester,
  ) async {
    _usePhoneSize(tester);
    final store = await _newStore();
    addTearDown(store.dispose);
    final repo = _AutoRepo();
    final platforms = await _mountFeed(tester, repo, store);
    await _pump(tester, 80);
    expect(platforms.last.opened, isNotEmpty);
    final firstDrama = _dramaOf(Uri.decodeFull(platforms.last.opened.last.uri));
    expect(firstDrama, isNot('?'));
    repo
      ..alwaysFailPreload = true
      ..holdResolve = true;

    for (final p in platforms) {
      p.reportPosition(const Duration(seconds: 90));
    }
    await _pump(tester, 80);
    expect(repo.preloads, isNotEmpty);
    final resolvesBefore = repo.resolves.length;
    final playersBefore = platforms.length;

    platforms.last.finishEpisode();
    await tester.pump(const Duration(milliseconds: 300));
    await _pump(tester, 5);
    expect(platforms.length, playersBefore, reason: '播完后先等 0.5 秒，不应立即跳下一部');
    expect(repo.resolves.length, resolvesBefore);
    expect(find.text('下一部还没加载好'), findsNothing);

    await tester.pump(const Duration(milliseconds: 300));
    await _pump(tester, 120);
    expect(repo.resolves.length, resolvesBefore + 1, reason: '延迟后应跳到下一部并开始加载（不再等预载）');
    final targetKey = repo.resolves.last;
    expect(targetKey, endsWith('1'), reason: '应加载下一部的第 1 集');
    expect(_dramaOf(targetKey), isNot(firstDrama));
    expect(find.text('下一部还没加载好'), findsNothing);

    // 约 4.5 秒：不出提示；超过 5 秒：出「下一部还没加载好」。
    await tester.pump(const Duration(milliseconds: 2000));
    await _pump(tester, 5);
    expect(find.text('下一部还没加载好'), findsNothing);
    await tester.pump(const Duration(milliseconds: 2000));
    await _pump(tester, 5);
    expect(find.text('下一部还没加载好'), findsOneWidget);
    expect(find.widgetWithText(OutlinedButton, '重试'), findsOneWidget);

    _completeLatest(repo, targetKey);
    await _pump(tester, 80);
    expect(find.text('下一部还没加载好'), findsNothing, reason: '加载成功后提示应自动消失');
    expect(platforms.last.state.playing, isTrue);
  });

  testWidgets('XQ-0176：连播下一部预载命中 → 0.5 秒后直接跳下一部并复用预载', (tester) async {
    _usePhoneSize(tester);
    final store = await _newStore();
    addTearDown(store.dispose);
    final repo = _AutoRepo();
    final platforms = await _mountFeed(tester, repo, store);
    await _pump(tester, 80);
    expect(platforms.last.opened, isNotEmpty);
    final firstDrama = _dramaOf(Uri.decodeFull(platforms.last.opened.last.uri));
    expect(firstDrama, isNot('?'));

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
    expect(repo.resolves.length, resolvesBefore, reason: '播完后先等 0.5 秒，不应立即跳下一部');
    expect(find.text('下一部还没加载好'), findsNothing);

    await tester.pump(const Duration(milliseconds: 300));
    await _pump(tester, 140);
    expect(platforms.last.opened, isNotEmpty, reason: '延迟后应跳到下一部并开始播放');
    final uri = Uri.decodeFull(platforms.last.opened.last.uri);
    expect(uri, contains('p-'), reason: '下一部应复用预载结果');
    expect(_dramaOf(uri), isNot(firstDrama));
    expect(_dramaOf(uri), _dramaOf(preloaded));
    expect(find.text('下一部还没加载好'), findsNothing);
    expect(repo.resolves.length, resolvesBefore, reason: '下一部应复用预载，不重新 resolve');
    expect(repo.preloads.last, preloaded);
  });
}
